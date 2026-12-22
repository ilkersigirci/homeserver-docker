# SpiceDB

Builds the pinned official SpiceDB release with the
[OpenID AuthZEN Authorization API 1.0](https://openid.net/specs/authorization-api-1_0.html)
beside it. SpiceDB has no AuthZEN API, and its maintainers name a proxy in
front of it as the way to one
([authzed discussion #2320](https://github.com/orgs/authzed/discussions/2320)).
[`src/main.go`](src/main.go) is that proxy and the whole feature: the
`authzen-spicedb` program, added to the official image, which is otherwise
unchanged.

The program uses Go's JSON and HTTP libraries and
[AuthZed's Go client](https://github.com/authzed/authzed-go). A subject,
action and resource map directly to a SpiceDB subject, permission and object.
The image contains no installation policy.

## AuthZEN API

The two supported operations use the default paths in
[§10.1](https://openid.net/specs/authorization-api-1_0.html#section-10.1).
Send a JSON object with the caller's bearer token. Each token holder can ask
about any subject. Keep SpiceDB's write key separate.

- **Access Evaluation** calls `CheckPermission`. A denial returns HTTP 200
  with `{"decision":false}`.
- **Resource Search** calls `LookupResources`. Repeat the same request with
  `page.token` set to the response's `page.next_token` until it is empty.
  Omitting `page.limit` selects the server's maximum. An explicit zero
  requests no results and ends the search. The first page and each evaluation
  read the latest committed state. Subsequent pages use the revision in the
  cursor.
- IDs outside SpiceDB's object alphabet grant nothing. Only the typed IDs
  and action reach SpiceDB. Request properties and context do not supply
  evidence for caveats, and conditional results are excluded.
- Batch evaluation, subject search and action search are unsupported and
  return HTTP 501. The API publishes no discovery metadata. The health
  endpoint checks the HTTP process only.

This internal HTTP deployment does not meet the HTTPS binding in
[§10](https://openid.net/specs/authorization-api-1_0.html#section-10).
A deployment claiming conformance needs TLS for the caller connection.
[§9.1.1](https://openid.net/specs/authorization-api-1_0.html#section-9.1.1)
also requires an HTTPS identifier when publishing metadata.

## Configuration

The image runs either program, each in a container of its own: SpiceDB with
the official entrypoint, and the API with the entrypoint `authzen-spicedb`,
whose settings the head of [`src/main.go`](src/main.go) documents.

## Removal

`TestSpiceDBHasNoAuthZENAPIOfItsOwn` in [`src/main_test.go`](src/main_test.go)
is the removal check. Every build asks the release's own SpiceDB an Access
Evaluation on its HTTP API, asks it for AuthZEN metadata, and reads the
server's options for the name. The build fails when any of the three finds
AuthZEN.

Then read the release notes, and when the official release serves the API,
remove this image: run the official image, point each service's AuthZEN address
at SpiceDB, and delete this context, its workflow and its Renovate rules. The
check finds an API only where the standard puts it, so also look for one in
the release notes at each upgrade.

## Updating

`IMAGE_VERSION` selects the official tag and the published tag. The build
checks formatting, vets the program and tests the HTTP API against that
release's own SpiceDB.

1. Renovate updates the tag and digest in `Dockerfile`. Read the release notes
    for an AuthZEN API and for changes to `CheckPermission` and
    `LookupResources`.
2. Update the Go image and, in `src/`, the modules. The host needs no Go:

    ```sh
    docker run --rm --user "$(id -u):$(id -g)" --env HOME=/tmp \
      --volume "$PWD/Dockerfiles/SpiceDB/src:/src" --workdir /src \
      <the Dockerfile's Go image> sh -c 'go get -u ./... && go mod tidy'
    ```

3. Build from the repository root and fix failures without skipping tests:

    ```sh
    docker build --progress=plain -t homeserver-spicedb:check Dockerfiles/SpiceDB
    ```

4. Run `uvx prek run --files <changed-files>`.
