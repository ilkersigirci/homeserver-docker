"""Open WebUI's per-user view of the gateway's OpenAI Vector Stores API."""

import asyncio
import os
import re
from contextlib import asynccontextmanager
from json import JSONDecodeError
from typing import Annotated, Any, Literal

import httpx
from fastapi import APIRouter, Depends, HTTPException, Query, Request
from fastapi.responses import StreamingResponse
from openai import APIError, APIStatusError
from open_webui.routers.files import get_max_file_size_bytes
from open_webui.utils.auth import get_verified_user
from open_webui.utils.openai_files import OPENAI_FILES_API_BASE_URL, get_client, upload_stream
from starlette.requests import ClientDisconnect

ENABLED = os.getenv('ENABLE_OPENAI_VECTOR_STORES', '').lower() == 'true'
router = APIRouter()
User = Annotated[object, Depends(get_verified_user)]
Payload = dict[str, Any]
STORE = re.compile(r'vs_[A-Za-z0-9_-]{1,128}')
FILE = re.compile(r'file-[A-Za-z0-9_-]{1,128}')
# Chat waits for retrieval before the first token. Workspace searches can wait longer.
CHAT_SEARCH_SECONDS = 15


@asynccontextmanager
async def gateway():
    if not ENABLED or not OPENAI_FILES_API_BASE_URL:
        raise HTTPException(503, 'Knowledge service is disabled.')
    try:
        yield
    except (APIStatusError, httpx.HTTPStatusError) as exc:
        status_code = exc.response.status_code
        reason = {
            400: 'The knowledge service rejected this request.',
            401: 'Sign in again to use knowledge.',
            403: 'Permission denied.',
            404: 'Knowledge base or file unavailable.',
            409: 'The file or knowledge base is unavailable in its current state.',
            413: 'The file exceeds the upload size limit.',
            416: 'Range outside the file.',
            422: 'The knowledge service rejected this request.',
        }.get(status_code, 'Knowledge service unavailable.')
        raise HTTPException(status_code, reason) from None
    except APIError:
        raise HTTPException(503, 'Knowledge service unavailable.') from None


@asynccontextmanager
async def catalog(request, user):
    async with gateway():
        async with await get_client(request, user, oauth_only=True) as client:
            # A committed upload or attachment may have lost its response.
            # Replaying it could turn success into a duplicate-file rejection.
            yield client.with_options(max_retries=0) if request.method == 'POST' else client


def path(store_id, file_id=None):
    if not STORE.fullmatch(store_id) or (file_id is not None and not FILE.fullmatch(file_id)):
        raise HTTPException(404, 'Knowledge base or file unavailable.')
    return f'/vector_stores/{store_id}' + (f'/files/{file_id}' if file_id else '')


async def page(client, url, after):
    params = {'limit': 100}
    if after:
        params['after'] = after
    return await client.get(url, cast_to=Payload, options={'params': params})


@router.get('')
async def stores(request: Request, user: User, after: str | None = None):
    async with catalog(request, user) as client:
        return await page(client, '/vector_stores', after)


@router.get('/options')
async def options(request: Request, user: User):
    async with catalog(request, user) as client:
        return await client.get('/vector_stores/options', cast_to=Payload)


@router.post('')
async def create(request: Request, user: User, body: dict):
    async with catalog(request, user) as client:
        return await client.post('/vector_stores', body=body, cast_to=Payload)


@router.get('/files')
async def available_files(request: Request, user: User, after: str | None = None, q: str = ''):
    params = {'publishable': 'true', 'limit': 30}
    if after:
        params['after'] = after
    if q:
        params['q'] = q
    async with catalog(request, user) as client:
        return await client.get('/files', cast_to=Payload, options={'params': params})


@router.get('/{store_id}')
async def store(request: Request, user: User, store_id: str):
    async with catalog(request, user) as client:
        return await client.get(path(store_id), cast_to=Payload, options={'params': {'include_permissions': 'true'}})


@router.post('/{store_id}')
async def update(request: Request, user: User, store_id: str, body: dict):
    async with catalog(request, user) as client:
        return await client.post(path(store_id), body=body, cast_to=Payload)


@router.delete('/{store_id}')
async def delete(request: Request, user: User, store_id: str):
    async with catalog(request, user) as client:
        return await client.delete(path(store_id), cast_to=Payload)


@router.get('/{store_id}/files')
async def files(request: Request, user: User, store_id: str, after: str | None = None):
    async with catalog(request, user) as client:
        return await page(client, path(store_id) + '/files', after)


@router.post('/{store_id}/files')
async def upload(request: Request, user: User, store_id: str):
    url = path(store_id) + '/files'
    # Keep the browser's boundary and declared length. Only Files API opens the form.
    media = request.headers.get('content-type', '')
    length = request.headers.get('content-length', '')
    if not media.startswith('multipart/form-data;') or 'boundary=' not in media:
        raise HTTPException(415, 'Expected a multipart file.')
    if not re.fullmatch(r'[0-9]{1,20}', length):
        raise HTTPException(411, 'Content-Length is required.')
    limit = await get_max_file_size_bytes()
    # Files API checks the exact file size after stripping multipart overhead.
    if limit is not None and int(length) > limit + 1024 * 1024:
        raise HTTPException(413, 'The file exceeds the upload size limit.')
    async with gateway():
        try:
            file_id = await upload_stream(request, user, limit)
        except ClientDisconnect:
            raise HTTPException(400, 'Upload cancelled.') from None
        except httpx.RequestError:
            raise HTTPException(503, 'Knowledge service unavailable.') from None
    # Reacquire the caller's token. A large transfer may outlive the first token.
    async with catalog(request, user) as client:
        try:
            return await client.post(url, body={'file_id': file_id}, cast_to=Payload)
        except APIStatusError as exc:
            # Only a definitive rejection is safe to undo. The attachment
            # may have committed before an upstream timeout.
            if exc.status_code in (400, 403, 404):
                # Another tab may already have attached it to a different store.
                await client.files.delete(file_id, extra_query={'if_detached': 'true'})
            raise


@router.post('/{store_id}/attach')
async def attach(request: Request, user: User, store_id: str, file_ids: list[str]):
    for file_id in file_ids:
        path(store_id, file_id)
    async with catalog(request, user) as client:
        if len(file_ids) == 1:
            return await client.post(path(store_id) + '/files', body={'file_id': file_ids[0]}, cast_to=Payload)
        return await client.post(path(store_id) + '/file_batches', body={'file_ids': file_ids}, cast_to=Payload)


@router.post('/{store_id}/files/{file_id}/retry')
async def retry(request: Request, user: User, store_id: str, file_id: str):
    async with catalog(request, user) as client:
        return await client.post(path(store_id, file_id) + '/retry', cast_to=Payload)


@router.delete('/{store_id}/files/{file_id}')
async def detach(request: Request, user: User, store_id: str, file_id: str):
    async with catalog(request, user) as client:
        return await client.delete(path(store_id, file_id), cast_to=Payload)


async def file_source(
    request: Request,
    user: User,
    store_id: str,
    file_id: str,
    output: Annotated[Literal['original', 'preview', 'text', 'excerpt', 'spreadsheet'] | None, Query(alias='format')] = None,
    retry: bool = False,
):
    path(store_id, file_id)
    headers = {'Accept-Encoding': 'identity'}
    params = {'format': output} if output else {}
    if retry and output == 'preview':
        params['retry'] = 'true'
    seekable = output in ('original', 'preview')
    if seekable and 'range' in request.headers:
        headers['Range'] = request.headers['range']
    async with catalog(request, user) as client:
        call = client.vector_stores.files.with_streaming_response.content
        try:
            async with call(
                file_id,
                vector_store_id=store_id,
                extra_query=params or None,
                extra_headers=headers,
            ) as response:
                yield response, output
        except APIStatusError as exc:
            if exc.status_code == 422 and output == 'preview':
                raise HTTPException(422, 'Unable to prepare the preview. Open Indexed text or download the original.') from None
            if exc.status_code == 409 and not seekable:
                raise HTTPException(409, 'Indexed text is unavailable. Check the file status in the list.') from None
            raise


@router.get('/{store_id}/files/{file_id}/content')
async def content(source: Annotated[tuple, Depends(file_source, scope='request')]):
    response, output = source
    media_type = response.headers.get('content-type', '').partition(';')[0].strip().lower()
    headers = {'X-Content-Type-Options': 'nosniff', 'Cache-Control': 'private, no-store'}
    pending = output == 'preview' and response.status_code == 202
    binary = output in ('original', 'preview', 'text') and not pending
    if pending:
        headers['Retry-After'] = response.headers.get('retry-after', '1')
    if binary:
        # A service that ignores format can return an indexed page with status 200.
        expected = 'application/pdf' if output == 'preview' else 'application/octet-stream'
        if media_type != expected:
            raise HTTPException(404, 'Original unavailable.')
        headers['Content-Disposition'] = 'attachment'
    elif media_type != 'application/json':
        raise HTTPException(502, 'Invalid indexed text response.')

    # The SDK decodes compressed bodies, so their wire offsets no longer apply.
    if 'content-encoding' not in response.headers:
        fields = ('content-length', 'accept-ranges', 'content-range') if binary else ('content-length',)
        headers.update({key: response.headers[key] for key in fields if key in response.headers})
    elif response.status_code == 206:
        raise HTTPException(502, 'Invalid partial response.')
    return StreamingResponse(response.iter_bytes(), response.status_code, headers, media_type)


@router.post('/{store_id}/search')
async def search(request: Request, user: User, store_id: str, body: dict):
    async with catalog(request, user) as client:
        return await client.post(path(store_id) + '/search', body=body, cast_to=Payload)


def selections(files):
    """Separate remote collections from local attachments without trusting their titles or ACLs."""
    identifiers = []
    local = []
    for item in files or []:
        key = item.get('id')
        if item.get('type') == 'collection' and isinstance(key, str) and STORE.fullmatch(key):
            if key not in identifiers:
                identifiers.append(key)
        else:
            local.append(item)
    if len(identifiers) > 8:
        raise HTTPException(400, 'Select up to eight knowledge bases.')
    return identifiers, local


async def sources(request, user, identifiers, prompt, chat_id: str | None = None):
    """Retrieve as the signed-in user immediately before ordinary model context assembly."""
    body = {'query': prompt.strip()[:8192], 'max_num_results': 5}
    headers = {'X-LiteLLM-Session-ID': chat_id} if chat_id else {}

    async with catalog(request, user) as client:
        async def lookup(key):
            try:
                async with asyncio.timeout(CHAT_SEARCH_SECONDS):
                    result = await client.post(
                        path(key) + '/search', body=body, options={'headers': headers}, cast_to=Payload
                    )
            except (APIError, TimeoutError, JSONDecodeError):
                # An unavailable store or a broken gateway reply affects only this selection.
                return None
            hits = result.get('data') if isinstance(result, dict) else None
            return hits if isinstance(hits, list) else None

        results = await asyncio.gather(*(lookup(key) for key in identifiers))

    hits = [(key, hit) for key, page in zip(identifiers, results) for hit in page or []]
    # One upload can belong to several stores. Keep its best match for each exact passage.
    passages = []
    seen = set()
    for key, hit in sorted(hits, key=lambda row: -row[1]['score']):
        for part in hit['content']:
            identity = (hit['file_id'], part['text'])
            if identity in seen:
                continue
            seen.add(identity)
            # WebUI uses source.id for citations unless metadata.source overrides it.
            passages.append({
                'source': {'type': 'vector_store', 'name': hit['filename'], 'id': f"{key}:{hit['file_id']}"},
                'document': [part['text']],
                'metadata': [{'vector_store_id': key}],
                'distances': [hit['score']],
            })
            if len(passages) == 8:
                return passages, results.count(None)
    return passages, results.count(None)
