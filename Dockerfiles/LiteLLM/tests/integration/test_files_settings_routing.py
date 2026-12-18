"""files-settings-routing.patch: every file operation goes to the files_settings backend."""


def test_every_file_operation_reaches_the_files_settings_backend(caller, file_requests):
    backends = {
        name: (request["deployment"], request["headers"]["authorization"])
        for name, request in file_requests(caller()).items()
    }
    assert backends == dict.fromkeys(backends, ("files-backend", "Bearer files-backend-key"))
