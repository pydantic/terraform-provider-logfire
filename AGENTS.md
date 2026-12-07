# Verification

Read [CONTRIBUTING.md](CONTRIBUTING.md) before changing this provider.
When implementing a new resource or adding fields from `openapi/api.json`, follow
[author-terraform-resource](.agents/skills/author-terraform-resource/SKILL.md) and
start with `python3 scripts/openapi-resource-brief.py`.
Use [verify-terraform-provider-logfire](.cursor/skills/verify-terraform-provider-logfire/SKILL.md)
and its feature map to select checks for the changed behavior before claiming
completion. Save the commands, exit codes, and observable results outside the
checkout. Report skipped checks and unmet prerequisites.

For API-backed changes, compare the affected behavior with platform's public
`api.json` (and the checked-in snapshot in `openapi/api.json`, which generates
`internal/client/openapi/client.gen.go` via `make generate-openapi`, updates
`internal/client/openapi/route_versions.json` via `scripts/sync-openapi.sh`, and
is validated by `go test ./internal/client -run '^TestOpenAPI'` plus
`internal/openapitest` in lifecycle mocks) and run the
provider safety/convention and local lifecycle tests (`make test`, including
`TestEmptyIDMakesNoRequests`, `TestDeleteNotFoundSucceeds`, and
`TestSchemaConventions`). Follow the "API Changes & Adding a New Resource"
conventions in [CONTRIBUTING.md](CONTRIBUTING.md) (call `r.client.OpenAPI()`
directly with `CheckOpenAPIResponse` and `WithRedactedSecrets` for standard CRUD
instead of adding thin per-feature client wrappers, and wrap local HTTP mocks with
`openapitest.NewServer` / `openapitest.WrapTransport`). Record which platform
revision the comparison covers (including when `openapi/source.json` lags
production). Live acceptance is an additional check when the change needs
runtime API evidence. It is not required for every change. Use an authorized
disposable target for it. Keep state and tokens private.
