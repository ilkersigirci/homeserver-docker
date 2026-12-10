import hashlib
import inspect
import json
import mimetypes
from base64 import b64encode
from copy import deepcopy
from pathlib import Path
from urllib.parse import urlsplit

import httpx
from openai import AsyncOpenAI, NotFoundError

from lfx.base.data import storage_utils
from lfx.custom.custom_component.component import Component
from lfx.io import IntInput, MessageInput, Output, SecretStrInput, StrInput
from lfx.schema.message import Message
from lfx.schema.openai_responses_compat import input_file_ids, input_image_blocks, input_image_parts
from lfx.utils import ssrf_httpx
from lfx.utils.secrets import secret_value_to_str


class OpenaiFilesAPI(Component):
    display_name = "OpenaiFilesAPI"
    description = "Read documents through the Files API and preserve images for vision models."
    icon = "Paperclip"
    name = "OpenaiFilesAPI"

    # Match the document types Open WebUI routes to the shared extraction service.
    document_extensions = {".pdf", ".docx", ".doc", ".pptx", ".ppt", ".xlsx", ".xls"}
    inputs = [
        MessageInput(name="message", display_name="Chat Input", required=True),
        StrInput(
            name="api_base",
            display_name="Files API Base URL",
            info="Base URL including /v1. Required for document attachments or external file IDs.",
        ),
        SecretStrInput(name="api_key", display_name="Files API Key", info="Bearer token for the Files API."),
        IntInput(name="timeout", display_name="Request Timeout", value=30, advanced=True),
        IntInput(
            name="processing_timeout",
            display_name="Processing Timeout",
            value=300,
            info="Maximum seconds to wait for each document's extraction.",
            advanced=True,
        ),
        IntInput(
            name="max_characters",
            display_name="Maximum Document Characters",
            value=200000,
            info="Combined extracted text limit. Larger documents need a retrieval flow; content is never truncated.",
            advanced=True,
        ),
        IntInput(
            name="max_image_bytes",
            display_name="Maximum Image Bytes",
            value=20 * 1024 * 1024,
            info="Combined download limit for distinct image file IDs in one request.",
            advanced=True,
        ),
    ]
    outputs = [Output(display_name="Message", name="message_output", method="build_message")]

    async def _cached_upload(self, client, path: str, api_base: str, api_key: str, user: str | None) -> str:
        from langflow.services.deps import get_cache_service

        # The native reader enforces the current graph's local/S3 file access scope.
        content = await storage_utils.read_file_bytes(storage_utils.to_storage_path(path))
        digest = hashlib.sha256(content).hexdigest()
        # A file ID belongs to its endpoint, credential and owner, never to another caller's cache.
        key = "files-api-upload:" + hashlib.sha256(
            json.dumps([api_base, api_key, user, path, digest]).encode()
        ).hexdigest()
        cache = get_cache_service()
        cached = cache.get(key)
        if inspect.isawaitable(cached):
            cached = await cached
        if isinstance(cached, str) and cached:
            try:
                await client.files.retrieve(cached)
            except NotFoundError:
                pass  # The original was deleted; replace the stale cached reference.
            else:
                return cached
        filename = Path(path).name
        uploaded = await client.files.create(
            file=(filename, content, mimetypes.guess_type(filename)[0] or "application/octet-stream"),
            purpose="user_data",
        )
        result = cache.set(key, uploaded.id)
        if inspect.isawaitable(result):
            await result
        return uploaded.id

    def _document_text(self, content) -> str:
        """The markdown files-api's parser made of a document (content?format=markdown)."""
        mime = content.response.headers.get("content-type", "").split(";", 1)[0].strip().lower()
        if mime != "text/markdown":
            # For example a proxy's sign-in page: never added as the document's text.
            raise ValueError(f"Files API returned {mime or 'no content type'} instead of markdown.")
        text = content.text
        if not text.strip():
            raise ValueError("Files API returned no readable document text.")
        return text

    async def _image_url(self, client, file_id: str, remaining: int) -> tuple[str, int]:
        metadata = await client.files.retrieve(file_id)
        if metadata.bytes > remaining:
            raise ValueError("Image files exceed Maximum Image Bytes.")
        # Without format, files-api returns the original upload, never extraction/OCR
        # results.
        async with client.files.with_streaming_response.content(
            file_id, extra_headers={"Accept": "image/*"},
        ) as response:
            mime = response.headers.get("content-type", "application/octet-stream").split(";", 1)[0].strip().lower()
            if mime == "application/octet-stream":
                mime = mimetypes.guess_type(metadata.filename)[0]
            if mime not in {"image/png", "image/jpeg", "image/webp", "image/gif"}:
                raise ValueError("Image file must contain PNG, JPEG, WebP, or GIF content.")
            content = bytearray()
            async for chunk in response.iter_bytes(chunk_size=64 * 1024):
                if len(content) + len(chunk) > remaining:
                    raise ValueError("Image files exceed Maximum Image Bytes.")
                content.extend(chunk)
        if not content:
            raise ValueError("Files API returned an empty image.")
        return f"data:{mime};base64,{b64encode(content).decode('ascii')}", len(content)

    async def build_message(self) -> Message:
        # The Responses endpoint validated this input; other runs, such as the Playground, have none.
        input_items = self.ctx.get("responses_input", [])
        file_ids = input_file_ids(input_items)
        contents = []
        latest_content = []
        for item in input_items if isinstance(input_items, list) else []:
            content = item.get("output") if item.get("type") == "function_call_output" else item.get("content")
            contents.append(content)
            if item.get("role") == "user":
                latest_content = content
        latest_images = input_image_parts(latest_content)
        # Client Tools Model replays every turn's images. Other flows answer the latest turn;
        # stored history keeps no image file IDs, so earlier ones are not downloaded.
        replayed = contents if self.ctx.get("responses_replays_input") else [latest_content]
        image_ids = [part["file_id"] for content in replayed for part in input_image_parts(content) if part.get("file_id")]
        documents = [
            file
            for file in self.message.files or []
            if isinstance(file, str) and Path(file).suffix.lower() in self.document_extensions
        ]
        if not file_ids and not documents and not latest_images and not image_ids:
            self.status = self.message
            return self.message

        sections = []
        image_urls = {}
        if file_ids or documents or image_ids:
            api_base = (self.api_base or "").strip().rstrip("/")
            if not api_base:
                raise ValueError("Files API Base URL is required for document attachments or external file IDs.")
            parsed = urlsplit(api_base)
            if parsed.query or parsed.fragment or parsed.username or parsed.password:
                raise ValueError("Files API Base URL cannot contain credentials, a query, or a fragment.")
            api_key = secret_value_to_str(self.api_key) if self.api_key else ""
            # files-api shows each file to its owner only. A key listed in its FILES_ADMINS reads
            # the request's file IDs as the end user the gateway names. Without that user it would
            # read any file by ID, so it refuses; Playground uploads are the key's own files.
            user = self.ctx.get("responses_safety_identifier")
            if (file_ids or image_ids) and not user:
                raise ValueError(
                    "File IDs need the end user's identity: call the flow through LiteLLM with caller_identity."
                )
            # Langflow's SSRF policy for SDK clients, as its model providers apply it: DNS-pinned
            # and without redirects, so credentials never follow one.
            _, client_kwargs = ssrf_httpx.ssrf_protected_httpx_client_kwargs_for_url(api_base)
            async with httpx.AsyncClient(**client_kwargs) as http_client, AsyncOpenAI(
                api_key=api_key or "unused",
                base_url=api_base,
                http_client=http_client,
                timeout=self.timeout,
                max_retries=0,
                default_query={"on_behalf_of": user} if user else None,
            ) as client:
                ids = list(file_ids)
                for path in dict.fromkeys(documents):
                    ids.append(await self._cached_upload(client, path, api_base, api_key, user))
                total = 0
                for file_id in dict.fromkeys(ids):
                    metadata = await client.files.wait_for_processing(
                        file_id,
                        poll_interval=2,
                        max_wait_seconds=self.processing_timeout,
                    )
                    if metadata.status != "processed":
                        raise ValueError(f"Files API extraction failed for {file_id} ({metadata.status}).")
                    # Every files-api parser writes its text as one markdown document.
                    content = await client.files.content(file_id, extra_query={"format": "markdown"})
                    text = self._document_text(content)
                    total += len(text)
                    if total > self.max_characters:
                        raise ValueError("Document text exceeds Maximum Document Characters. Use a retrieval flow.")
                    # Transport IDs are not IDs understood by the caller's file tools.
                    label = json.dumps(metadata.filename, ensure_ascii=False)
                    sections.append(f"Document {label} (already extracted; use this content directly):\n{text}")
                remaining = self.max_image_bytes
                for file_id in dict.fromkeys(image_ids):
                    image_urls[file_id], size = await self._image_url(client, file_id, remaining)
                    remaining -= size

        if image_urls:
            # Run-local only: preserve original references and their turn associations.
            self.update_ctx({"responses_image_urls": image_urls})
        images = input_image_blocks(latest_content, image_urls=image_urls)

        # Langflow's inherited __deepcopy__ does not preserve the Message type.
        message = await Message.create(**deepcopy(self.message.model_dump()))
        # Avoid extracting the same PDFs again through native Message.to_lc_message.
        message.files = [file for file in message.files or [] if file not in documents]
        if sections:
            message.text = "\n\n".join([message.text, *sections]).strip()
        message.content_blocks.extend(images)
        if (sections or images) and message.has_id():
            # Chat Input has already stored this turn. Keep its resolved content for memory.
            message = await self.send_message(message)
        self.status = message
        return message
