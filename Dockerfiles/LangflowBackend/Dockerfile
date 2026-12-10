ARG IMAGE_VERSION=1.14.0
FROM langflowai/langflow-backend:${IMAGE_VERSION}@sha256:88ebccb19aa3f4ca6dd6e20ef29a58d0acf5979492fe0ee14c29b14c72ceb32f

USER 0

COPY patches/openai-responses.patch /tmp/openai-responses.patch

RUN set -eux; \
    microdnf install -y patch; \
    site_packages="$(python -c 'import site; print(site.getsitepackages()[0])')"; \
    cd "${site_packages}"; \
    patch --batch --forward --fuzz=0 --strip=4 < /tmp/openai-responses.patch; \
    # The versions the full langflow package requires; resolving them keeps their openai<3 bound.
    uv pip install --python /app/.venv/bin/python \
      'lfx-openai==0.2.1' 'lfx-openai-compatible==0.2.1' 'langchain-openai==1.8.8'; \
    microdnf remove -y patch; \
    microdnf clean all; \
    rm -f /tmp/openai-responses.patch

USER user

ENV LANGFLOW_COMPONENTS_PATH=/app/custom_components
COPY --chown=1000:0 components /app/custom_components

COPY --chown=1000:0 tests /tmp/langflow-backend-tests

RUN set -eux; \
    export LANGFLOW_CONFIG_DIR=/tmp/langflow-build-check; \
    python -m unittest discover -s /tmp/langflow-backend-tests -v; \
    python -c 'from langflow.main import create_app; from langflow.plugin_routes import _get_route_keys; assert ("/api/v1/responses", "POST") in _get_route_keys(create_app())'; \
    rm -rf /tmp/langflow-backend-tests /tmp/langflow-build-check
