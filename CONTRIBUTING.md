# Contributing

This is the source provider. Pulumi and Crossplane releases are generated from
released versions of this repo.

## Local Checks

```bash
make fmt
make generate
make lint
make test
```

The Go suite includes Terraform CLI tests against local APIs, so it needs no
Logfire credentials. Install Terraform locally or set `TF_ACC_TERRAFORM_PATH`
to avoid repeated downloads.

`make test-e2e` runs the lifecycle and failure tests with the existing Terraform
test framework. These tests cover Slack settings, partial creation recovery,
and create requests after lost responses or rate limits. CI runs them on
Terraform 1.8 and 1.14. Reuse existing lifecycle and acceptance tests. Extend them
when the changed behavior lacks coverage. Use unit tests for behavior a CLI flow
cannot reach.

`make generate` refreshes the Terraform Registry docs in `docs/`. Commit those
docs whenever schema, examples, descriptions, or validators change. When adding
a new resource or additive schema attributes, run `make update-schema-lock` and
commit `openapi/provider-schema-lock.json` (which rejects breaking schema
changes automatically).

## API Changes & Adding a New Resource

Public API DTOs, request builders, and `*openapi.ClientWithResponses` methods are generated from `openapi/api.json` (tracked with `openapi/source.json`) into `internal/client/openapi/client.gen.go`:

```bash
./scripts/sync-openapi.sh   # fetch latest production OpenAPI snapshot and update route_versions.json
make generate-openapi       # regenerate internal/client/openapi/client.gen.go via oapi-codegen
```

For API-backed changes, keep the OpenAPI snapshot, Terraform schema, docs, validators, and tests in sync. Standard CRUD resources should follow these conventions (enforced by `TestOpenAPI*`, `TestOpenAPIResourceFieldCoverage`, `TestEmptyIDMakesNoRequests`, `TestDeleteNotFoundSucceeds`, and `TestSchemaConventions`):

1. **Client layer:** Call `r.client.OpenAPI()` (`*openapi.Client`) directly from `internal/provider/` together with `logclient.DecodeOpenAPIResponse`, `logclient.CheckOpenAPIResponse`, and `logclient.WithRedactedSecrets(ctx, ...)` (see `gateway_settings_resource.go`, `gateway_spending_limits_resource.go`, `read_token_resource.go`, and `pagerduty_service_data_source.go`). Only add a wrapper in `internal/client/` when a resource needs non-trivial pagination, custom media types, or complex discriminated-union conversion.
2. **Schema:** Embed `configured`. Use `Attributes` only (no `Blocks`). Give `id` `Computed: true` + `stringplanmodifier.UseStateForUnknown()`, immutable create-only identifiers (`project_id`, immutable slugs/kinds) `RequiresReplace()`, and immutable timestamps `UseStateForUnknown()`. Avoid `ModifyPlan` and private state unless strictly required.
3. **Defaults & nullability:** Static API defaults use `Optional: true, Computed: true` + a static `Default`; nullable fields without defaults use `Optional: true` only. Do not invent "omit = leave unmanaged" state-merging (`lifecycle { ignore_changes }` handles that). Use `nullable.go` helpers consistently and never silently trim user config.
4. **Validation:** Prefer static OpenAPI-derivable validators (`OneOf`, `LengthBetween`, `Between`, `RegexMatches`) and let the backend return `400`/`422` for domain and cross-field rules. Only duplicate checks in CRUD to prevent panics or silent state corruption (e.g. for Upjet callers that bypass config validators).
5. **CRUD & Upjet safety:**
   - `Create`: `POST` requests do not auto-retry on 5xx/network errors by default (only on `429` with `X-RateLimit-Resource: public_api`); use `logclient.WithIdempotentRetry(ctx)` only for genuinely idempotent `POST` routes.
   - `Read`: If `state.ID.ValueString() == ""`, call `resp.State.RemoveResource(ctx)` with zero API calls. Treat `404` (and `projectMissing(...)` for every project-scoped resource) as `RemoveResource`.
   - `Update` / `Delete`: Guard with `missingID(state.ID, &resp.Diagnostics)`. Always treat `404` (and `projectMissing(...)` on project-scoped resources) as success in `Delete` (except singleton `PATCH`/`PUT` resets, where a `404` on an existing scope indicates an older self-hosted instance).
6. **Canonical import IDs (`/` separator, zero API calls):** Implement `ResourceWithImportState` using `<id>` (org-scoped), `<project_id>/<id>` (project-scoped), `<project_id>/<parent_id>/<id>` (nested child), `<slug>` (natural key), or `"organization"`/`"instance"`/`<project_id>` (singleton). Set attributes only and let Terraform's post-import `Read` verify existence and populate state.
7. **Secrets & self-hosted versions:** Always set `Sensitive: true` on secret/credential attributes and pass write-only secrets through `logclient.WithRedactedSecrets(ctx, ...)`. Rely on `internal/client/openapi/route_versions.json` (auto-updated by `scripts/sync-openapi.sh`) and `CheckOpenAPIResponse` for self-hosted minimum-release 404 hints.
8. **Docs & tests:** Rely on `make generate` (`tfplugindocs`) + `examples/resources/` rather than hand-maintained `templates/resources/*.md.tmpl`. Keep schema `MarkdownDescription` wording tool-neutral (avoid `Terraform`, `terraform apply`, or `lifecycle { ... }` prose so downstream `pulumi-logfire` doc generation does not drop descriptions). Add a local `<resource>_lifecycle_test.go` backed by `openapitest.NewServer` (which validates every mocked request and response against `openapi/api.json` with OpenAPI 3.1 / JSON Schema 2020-12 checks) covering Create, No-op plan, Update/Replace, Drift, Import (`ImportStateVerify: true`), 404 Read removal, and Delete.

To inspect unimplemented OpenAPI routes or draft a resource with an agent (locally or via `.github/workflows/author-resource.yml`), see `.agents/skills/author-terraform-resource/SKILL.md` and run `python3 scripts/openapi-resource-brief.py --list-unimplemented`.

Acceptance tests use real Logfire resources:

```bash
TF_ACC=1 LOGFIRE_API_KEY="pylf_v2_..." make testacc
```

## Versioning

The provider follows semantic versioning. Before 1.0, a breaking change bumps
the minor version. Every other change bumps the patch. From 1.0, a breaking
change bumps the major version, a feature bumps the minor version, and a fix
bumps the patch.

A breaking change needs a changelog entry. The entry names what breaks and
gives the migration steps. The GitHub release notes repeat them.

Keep a deprecated attribute or resource for at least one minor release. Set the
schema `Deprecated` marker. Add the changelog entry in the release that
deprecates it, and name the release that removes it.

## Release

Move the `Unreleased` changelog section under the new version. Tag `main` with
`vX.Y.Z`, push the tag, and verify the GitHub release plus the Terraform
Registry version. Then update Pulumi and Crossplane from that release.

## Documentation deployment

After a stable provider release succeeds, `trigger-docs` requests a deployment in
`pydantic/unified-docs`. The site resolves the latest stable provider tag and reads
its generated resource docs, provider schema, and examples. Prereleases do not
request a deployment.

Configure the `DOCS_APP_ID` Actions variable and `DOCS_APP_PRIVATE_KEY` Actions
secret in this repository. Use the docs GitHub App installed on `pydantic/unified-docs`,
with permission to create repository dispatch events there.
