---
name: author-terraform-resource
description: Author or extend a Terraform resource or data source in pydantic/terraform-provider-logfire from openapi/api.json, with Pulumi-bridge-friendly docs and OpenAPI 3.1 validated lifecycle tests.
---

# Author a Terraform Resource from OpenAPI

Use this skill when implementing a new `logfire_*` Terraform resource/data source or adding new fields from an OpenAPI sync diff in `pydantic/terraform-provider-logfire`.

## 1. Inspect the OpenAPI Contract First

Generate a deterministic brief for the target routes before writing any Go code:

```bash
python3 scripts/openapi-resource-brief.py --list-unimplemented
python3 scripts/openapi-resource-brief.py \
  --path-prefix "/v1/..." \
  --resource-name "logfire_<name>"
```

Check:
- Generated DTOs and `*openapi.Client` request/response methods in `internal/client/openapi/client.gen.go`.
- Whether any route is marked `x-stability: beta` (document Beta status and backend rollout requirements clearly).
- Minimum self-hosted Logfire release in `internal/client/openapi/route_versions.json`.
- Whether `openapi/coverage.json` lists the routes under `not_yet_implemented` (remove every covered route once implemented; `TestOpenAPIRouteCoverage` fails on stale ignored entries).

## 2. Standard Resource Conventions (Enforced by CI)

Follow `CONTRIBUTING.md` ("API Changes & Adding a New Resource"). Reference clean examples: `gateway_settings_resource.go`, `gateway_spending_limits_resource.go`, `read_token_resource.go`, `pagerduty_service_data_source.go`.

1. **Direct OpenAPI client calls:** Embed `configured` and call `r.client.OpenAPI()` directly from `internal/provider/` using `logclient.DecodeOpenAPIResponse`, `logclient.CheckOpenAPIResponse`, and `logclient.WithRedactedSecrets(ctx, ...)`.
   - **Missing-route `404` classification (`route_versions.json`):** For **org/instance-scoped** collection or singleton routes recorded in `internal/client/openapi/route_versions.json`, pass the OpenAPI `routePath` template constant (e.g. `"/api/v1/..."`, never `""`) to `DecodeOpenAPIResponse` / `CheckOpenAPIResponse` so an unrouted `404` on an older self-hosted instance surfaces a clear minimum-version error instead of silently removing state.
   - **Project-scoped `404` ordering:** For **project-scoped** resources, pass `""` to `DecodeOpenAPIResponse` / `CheckOpenAPIResponse`, check `projectMissing(ctx, r.client, projectID, err)` first, and then call `logclient.UnavailableIfMissingRoute(err, method, routePath, "", "")` (see `gateway_project_spending_limits_resource.go`). Passing `routePath` directly converts an unrouted `404` into `*EndpointUnavailableError` before `projectMissing` can inspect it.
   - **Collection vs. parameterized item routes:** `scripts/sync-openapi.sh` automatically records collection/singleton routes in `route_versions.json` and skips parameterized `/{id}/` item routes. Only add an item `GET` route to `route_versions.json` (or pass an explicit `minimumRelease` to `UnavailableIfMissingRoute` on item `Read`) after verifying the backend's domain item-not-found response returns a specific `detail` message rather than FastAPI's generic `{"detail": "Not Found"}` — otherwise Phase 6 out-of-band `404` state removal will error instead of calling `RemoveResource`.
   - Do **not** add thin CRUD wrappers in `internal/client/` unless a resource needs non-trivial pagination, custom media types, or complex union conversion.
2. **Schema invariants (`TestSchemaConventions`):**
   - Use `Attributes` only — **never** add `Blocks`.
   - `id`: `Computed: true` with `stringplanmodifier.UseStateForUnknown()`.
   - Immutable create-only identifiers (e.g. `project_id`, immutable `slug`/`kind`/`name`): `RequiresReplace()`.
   - Immutable timestamps (`created_at`): `Computed: true` with `stringplanmodifier.UseStateForUnknown()`.
   - Avoid `ModifyPlan` and private state unless strictly required.
   - Secret/credential attributes (including secret-bearing URLs): `Sensitive: true` + `logclient.WithRedactedSecrets`.
3. **Defaults & nullability:**
   - Static API defaults → `Optional: true, Computed: true` + static `Default`.
   - Nullable fields with no default → `Optional: true` only; use `nullable.go` helpers consistently.
   - Do **not** implement "omit = leave unmanaged" state-merging (`ignore_changes` handles that).
   - Never silently trim or rewrite user config.
4. **Validation:** Prefer static OpenAPI-derivable validators (`OneOf`, `LengthBetween`, `Between`, `RegexMatches`). Let the backend return `400`/`422` for domain/cross-field rules.
5. **CRUD & Upjet/Crossplane safety (`TestEmptyIDMakesNoRequests`, `TestDeleteNotFoundSucceeds`):**
   - `Create`: Non-idempotent `POST` does not auto-retry on 5xx/network errors (only `429` with `X-RateLimit-Resource: public_api`). Use `logclient.WithIdempotentRetry(ctx)` only when `POST` is strictly idempotent.
   - `Read`: If `state.ID.ValueString() == ""`, call `resp.State.RemoveResource(ctx)` with **zero** HTTP calls. Treat `404` (and `projectMissing(...)` for every project-scoped resource) as `RemoveResource`.
   - `Update` / `Delete`: Guard with `missingID(state.ID, &resp.Diagnostics)`. Always treat `404` (and `projectMissing(...)` on project-scoped resources) as success in `Delete`.
6. **Canonical import IDs (`ResourceWithImportState`, zero API calls):**
   - Use `/` separators only: `<id>` (org-scoped), `<project_id>/<id>` (project-scoped), `<project_id>/<parent_id>/<id>` (nested child), `<slug>` (natural key), or `"organization"`/`"instance"`/`<project_id>` (singleton).
   - Populate ID attributes only and let Terraform's post-import `Read` verify existence and populate state.

## 3. Pulumi-Bridge-Friendly Documentation

`pydantic/pulumi-logfire` generates its docs directly from `docs/resources/*.md`. The Pulumi Terraform bridge **drops** descriptions that contain Terraform-specific phrasing (`<elided>` warnings).

- Keep schema `MarkdownDescription` text **tool-neutral**: say "the provider", "an update", "configuration", or "ignoring changes to `<attr>`" — **avoid** writing `Terraform`, `terraform apply`, `terraform state`, `lifecycle { ... }`, or `lifecycle.ignore_changes` in attribute/resource descriptions.
- Rely on `make generate` (`tfplugindocs`) + `examples/resources/logfire_<name>/resource.tf` and `import.sh` (do **not** hand-maintain `templates/resources/*.md.tmpl` unless strictly necessary).
- In `import.sh`, use a single simple `terraform import logfire_<name>.example "<canonical_id>"` line without quotes around the resource address.

## 4. OpenAPI 3.1 Validated Lifecycle Tests

Add `internal/provider/<name>_lifecycle_test.go` backed by `openapitest.NewServer(t, handler)` (every mocked request and response is automatically validated against `openapi/api.json` with OpenAPI 3.1 / JSON Schema 2020-12 checks).

Cover all 8 standard lifecycle phases:
1. Create
2. No-op plan (idempotency)
3. Update (and/or ForceNew replacement for immutable attributes)
4. Out-of-band drift detection on Read
5. Import (`ImportStateVerify: true`, ignoring write-only secrets if any)
6. Out-of-band `404` Read → state removal (plus `projectMissing` if project-scoped)
7. Delete (including `404` Delete succeeds)
8. Older self-hosted instance (`TestLifecycle<Name>OnOlderLogfire`) when `route_versions.json` records a minimum release: verify an unrouted `404` returns a clear minimum-version error instead of removing state.

Register the resource in `internal/provider/provider.go` and `internal/provider/openapi_field_coverage_test.go` so auto-discovered suites (`TestSchemaConventions`, `TestOpenAPIResourceFieldCoverage`, `TestEmptyIDMakesNoRequests`, `TestDeleteNotFoundSucceeds`) cover it automatically.

## 5. Verification Gate & PR Checklist

Run every check before finishing (refreshing `openapi/provider-schema-lock.json` via `make update-schema-lock` whenever adding a resource or additive schema fields):

```bash
make update-schema-lock
make generate
make fmt
make lint
make test
```

Then:
- Add a concise entry under `## Unreleased` in `CHANGELOG.md` (note any Beta stability or minimum self-hosted Logfire release).
- In the PR summary, explicitly list any design choices that deserve human review (resource/attribute naming, ForceNew boundaries, write-only secrets, or OpenAPI schema edge cases).
