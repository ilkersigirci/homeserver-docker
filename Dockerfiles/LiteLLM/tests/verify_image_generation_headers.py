"""Check OpenAI image generation sends header containers only as HTTP headers.

With forward_traceparent_to_llm_provider, the proxy puts the caller's
traceparent in extra_headers, so a plain proxied image request carries one.
Only the provider is a fake.
"""

import asyncio
import json
from collections.abc import Iterator
from typing import Final

import httpx
import litellm
from openai import AsyncOpenAI, OpenAI

API_BASE: Final = "https://images.check/v1"
MODEL: Final = "gpt-image-1"
PROMPT: Final = "A small red circle on a white background"
SIZE: Final = "1024x1024"
TRACEPARENT: Final = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
FORWARDED: Final = ("x-check-forwarded", "client-header")
PNG: Final = (  # 1x1 PNG
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
)
HEADER_CONTAINERS: Final = frozenset({"extra_headers", "headers"})

sent: list[httpx.Request] = []


def provider(request: httpx.Request) -> httpx.Response:
    sent.append(request)
    return httpx.Response(200, json={"created": 1700000000, "data": [{"b64_json": PNG}]})


def keys(value: object) -> Iterator[str]:
    if isinstance(value, dict):
        for key, item in value.items():
            yield key
            yield from keys(item)
    elif isinstance(value, list):
        for item in value:
            yield from keys(item)


def call_kwargs() -> dict[str, object]:
    # No additional_drop_params: the request must succeed as sent.
    return {
        "model": f"openai/{MODEL}",
        "prompt": PROMPT,
        "size": SIZE,
        "extra_headers": {"traceparent": TRACEPARENT},
        "headers": dict([FORWARDED]),
    }


def check(path: str, response: litellm.ImageResponse) -> None:
    assert len(sent) == 1, (path, sent)
    request: Final = sent.pop()
    assert request.url == f"{API_BASE}/images/generations", (path, request.url)
    assert request.headers.get("traceparent") == TRACEPARENT, (path, request.headers)
    assert request.headers.get(FORWARDED[0]) == FORWARDED[1], (path, request.headers)

    body: Final = json.loads(request.content)
    assert HEADER_CONTAINERS.isdisjoint(keys(body)), (path, body)
    assert TRACEPARENT not in request.content.decode(), (path, body)
    assert (body.get("model"), body.get("prompt"), body.get("size")) == (MODEL, PROMPT, SIZE), (path, body)
    assert response.data[0].b64_json == PNG, (path, response)


def check_sync() -> None:
    with httpx.Client(transport=httpx.MockTransport(provider)) as http:
        client: Final = OpenAI(api_key="provider-key", base_url=API_BASE, http_client=http, max_retries=0)
        check("sync", litellm.image_generation(**call_kwargs(), client=client))


async def check_async() -> None:
    async with httpx.AsyncClient(transport=httpx.MockTransport(provider)) as http:
        client: Final = AsyncOpenAI(api_key="provider-key", base_url=API_BASE, http_client=http, max_retries=0)
        check("async", await litellm.aimage_generation(**call_kwargs(), client=client))


def main() -> None:
    check_sync()
    asyncio.run(check_async())
    print("OpenAI image generation header checks passed")


if __name__ == "__main__":
    main()
