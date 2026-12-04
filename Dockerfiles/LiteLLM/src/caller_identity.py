"""Tell a model backend which user is calling.

LiteLLM passes a client's ``safety_identifier`` and ``user`` fields to the
provider as sent, so a backend cannot believe them. For a deployment whose
``model_info`` sets ``caller_identity: true``, this
``litellm_settings.callbacks`` hook replaces them with the authenticated key's
or token's user id, as ``safety_identifier``, OpenAI's end-user field. A caller
without a user id, such as a service account, is sent with neither field.

The backend may then act for that user, but only if nothing else can reach it:
keep its ``api_key`` to this proxy.
"""

from litellm.integrations.custom_logger import CustomLogger
from litellm.types.utils import CallTypes

# The calls that carry a request body to stamp; the rest address a response by ID.
_STAMPED = {CallTypes.aresponses, CallTypes.acompletion}


class CallerIdentity(CustomLogger):
    async def async_pre_call_deployment_hook(self, kwargs: dict, call_type: CallTypes | None) -> dict | None:
        if call_type not in _STAMPED or not (kwargs.get("model_info") or {}).get("caller_identity"):
            return None
        # The proxy's own record of the authenticated caller, under the name each route uses.
        caller = kwargs.get("litellm_metadata") or kwargs.get("metadata") or {}
        request = {name: value for name, value in kwargs.items() if name not in ("user", "safety_identifier")}
        user_id = caller.get("user_api_key_user_id")
        return {**request, "safety_identifier": user_id} if user_id else request


stamp = CallerIdentity()
