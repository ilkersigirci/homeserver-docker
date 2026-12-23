"""Open WebUI's per-user view of the gateway's OpenAI Vector Stores API."""

import asyncio
import os
import re
from contextlib import asynccontextmanager
from typing import Annotated, Any

from fastapi import APIRouter, Depends, HTTPException, Request, UploadFile
from openai import APIError, APIStatusError
from open_webui.utils.auth import get_verified_user
from open_webui.utils.openai_files import OPENAI_FILES_API_BASE_URL, get_client

ENABLED = os.getenv('ENABLE_OPENAI_VECTOR_STORES', '').lower() == 'true'
router = APIRouter()
User = Annotated[object, Depends(get_verified_user)]
Payload = dict[str, Any]
STORE = re.compile(r'vs_[A-Za-z0-9_-]{1,128}')
FILE = re.compile(r'file-[A-Za-z0-9_-]{1,128}')


@asynccontextmanager
async def catalog(request, user):
    if not ENABLED or not OPENAI_FILES_API_BASE_URL:
        raise HTTPException(503, 'Knowledge service is disabled.')
    try:
        async with await get_client(request, user, oauth_only=True) as client:
            # A committed upload or attachment may have lost its response.
            # Replaying it could turn success into a duplicate-file rejection.
            yield client.with_options(max_retries=0) if request.method == 'POST' else client
    except APIStatusError as exc:
        reason = {
            400: 'The knowledge service rejected this request.',
            401: 'Sign in again to use knowledge.',
            403: 'Permission denied.',
            404: 'Knowledge base or file unavailable.',
            409: 'The file is still being processed.',
        }.get(exc.status_code, 'Knowledge service unavailable.')
        raise HTTPException(exc.status_code, reason) from None
    except APIError:
        raise HTTPException(503, 'Knowledge service unavailable.') from None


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
async def upload(request: Request, user: User, store_id: str, file: UploadFile):
    url = path(store_id) + '/files'
    async with catalog(request, user) as client:
        uploaded = await client.files.create(
            file=(file.filename, file.file, file.content_type or 'application/octet-stream'), purpose='assistants'
        )
        try:
            return await client.post(url, body={'file_id': uploaded.id}, cast_to=Payload)
        except APIStatusError as exc:
            # Only a definitive rejection is safe to undo. The attachment
            # may have committed before an upstream timeout.
            if exc.status_code in (400, 403, 404):
                await client.files.delete(uploaded.id)
            raise


@router.delete('/{store_id}/files/{file_id}')
async def detach(request: Request, user: User, store_id: str, file_id: str):
    async with catalog(request, user) as client:
        return await client.delete(path(store_id, file_id), cast_to=Payload)


@router.get('/{store_id}/files/{file_id}/content')
async def content(request: Request, user: User, store_id: str, file_id: str):
    async with catalog(request, user) as client:
        return await client.get(path(store_id, file_id) + '/content', cast_to=Payload)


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


async def sources(request, user, identifiers, prompt):
    """Retrieve as the signed-in user immediately before ordinary model context assembly."""
    body = {'query': prompt.strip()[:8192], 'max_num_results': 5}

    async with catalog(request, user) as client:
        async def lookup(key):
            try:
                result = await client.post(path(key) + '/search', body=body, cast_to=Payload)
            except APIError:
                # A department selection can expire or become inaccessible between turns.
                return None
            return result['data']

        results = await asyncio.gather(*(lookup(key) for key in identifiers))

    hits = [(key, hit) for key, page in zip(identifiers, results) for hit in page or []]
    passages = [
        {
            'source': {'type': 'vector_store', 'name': hit['filename'], 'id': f"{key}:{hit['file_id']}"},
            'document': [part['text'] for part in hit['content']],
            'metadata': [{'source': hit['filename'], 'vector_store_id': key} for _ in hit['content']],
            'distances': [hit['score'] for _ in hit['content']],
        }
        for key, hit in sorted(hits, key=lambda row: -row[1]['score'])[:8]
    ]
    return passages, results.count(None)
