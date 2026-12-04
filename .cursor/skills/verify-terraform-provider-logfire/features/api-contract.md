# Platform API and Terraform schema

The provider's HTTP routes, JSON fields, response handling, and scopes must match
the relevant public Logfire API. Its Terraform schema also controls generated docs.

## Sub-features

- `api-routes` compares affected HTTP methods and paths with the public API.
- `api-payloads` compares request fields, response fields, nullability, defaults, and errors.
- `api-scopes` checks the credential scopes required by the affected operations.
- `api-terraform` keeps provider schema, examples, validators, and generated docs consistent.

## How to get to it (user POV)

Terraform resource actions call the public Logfire API. The platform checkout
tracks its schema at `src/services/logfire-backend/logfire_backend/tests/openapi/api.json`.
A running instance serves it at `/api/openapi.json`.

## Driving it with Git and the existing checks

The repository checks in a snapshot of production Logfire's public OpenAPI schema
at `openapi/api.json` (with provenance in `openapi/source.json`), generates
`internal/client/openapi/client.gen.go` via `make generate-openapi`, and tracks
minimum self-hosted route releases in `internal/client/openapi/route_versions.json`.
Start by running the contract suite against the checked-in snapshot:

```bash
go test -v ./internal/client -run '^TestOpenAPI'
```

When verifying against an unreleased or specific platform revision, set
`PLATFORM_REPO` to the relevant platform checkout and `PLATFORM_REV` to the
target revision and compare its `api.json` with `openapi/api.json`:

```bash
: "${PLATFORM_REPO:?Select the platform checkout}"
: "${PLATFORM_REV:?Select the platform revision for this task}"
api_schema=src/services/logfire-backend/logfire_backend/tests/openapi/api.json
platform_sha=$(git -C "$PLATFORM_REPO" rev-parse "$PLATFORM_REV^{commit}") &&
printf '%s\n' "$platform_sha" > "$RUN_DIR/evidence/platform-sha.txt" &&
git -C "$PLATFORM_REPO" show "$platform_sha:$api_schema" > "$RUN_DIR/evidence/api.json" &&
shasum -a 256 "$RUN_DIR/evidence/api.json" > "$RUN_DIR/evidence/api.sha256" || exit 1
```

Read the affected operations and referenced component schemas. The schema's
`servers` prefix is `/api`. For resource paths such as `/v1/projects/`, the Go
client uses `/api/v1/projects/`. Compare them with `internal/client/` (or direct
`r.client.OpenAPI()` calls in `internal/provider/`), the affected provider
resource, and existing request and lifecycle test fixtures. Record the methods,
fields, scopes, and resource actions checked. `info.version` does not identify a
platform release.

Use the [shared Drive checks](../SKILL.md#drive). Review the generated
documentation diff.

## Gotchas

- `openapi/api.json` is synced from production Logfire releases (`scripts/sync-openapi.sh`); unreleased platform changes will differ until released and synced.
- `make generate-openapi` regenerates `internal/client/openapi/client.gen.go` via `oapi-codegen`, and `TestOpenAPI*` validates request builders, client/provider coverage, required-nullable fields, and `route_versions.json`.
- `make generate` uses the Go provider schema through `tfplugindocs` to refresh `docs/`.
- Local lifecycle tests wrapped with `internal/openapitest` (`openapitest.NewServer` / `openapitest.WrapTransport`) validate requests and responses against `openapi/api.json` at test time, catching schema, format, status-code, and undeclared-field drift; still compare with platform's `api.json` when targeting unreleased platform changes or mocks not yet wrapped with `openapitest`.
- Schema shape does not prove route availability, authorization, or applied fields. `TestSloDeliveryOnOlderLogfire` checks backends that accept but ignore `alerts`.
- An untracked schema copy without a known source revision cannot establish release compatibility. Record the gap and continue the local checks.
