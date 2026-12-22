"""Strip client identities from Responses and Chat Completions.

Only a deployment marked ``caller_identity: true`` receives the authenticated
user as ``safety_identifier``. Keep its backend API key private to this proxy.
"""

from litellm.integrations.custom_logger import CustomLogger
from litellm.types.utils import CallTypes

# The calls that carry a request body to stamp; the rest address a response by ID.
_STAMPED = {CallTypes.aresponses, CallTypes.acompletion}


class CallerIdentity(CustomLogger):
    async def async_pre_call_deployment_hook(self, kwargs: dict, call_type: CallTypes | None) -> dict | None:
        if call_type not in _STAMPED:
            return None
        # A missing deployment flag must never let the client choose the backend's user.
        request = {name: value for name, value in kwargs.items() if name not in ("user", "safety_identifier")}
        if (kwargs.get("model_info") or {}).get("caller_identity") is True:
            # The proxy records the authenticated caller under different names on the two routes.
            caller = kwargs.get("litellm_metadata") or kwargs.get("metadata") or {}
            if user_id := caller.get("user_api_key_user_id"):
                request["safety_identifier"] = user_id
        return request


stamp = CallerIdentity()
