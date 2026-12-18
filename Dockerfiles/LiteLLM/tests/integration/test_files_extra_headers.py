"""files-extra-headers.patch: every file operation tells the files backend who is calling."""


def test_every_file_operation_carries_the_callers_identity(caller, file_requests):
    user = caller()
    senders = {
        name: request["headers"].get("x-litellm-user_api_key_user_id") for name, request in file_requests(user).items()
    }
    assert senders == dict.fromkeys(senders, user.user_id)
