## Unreleased

FEATURES:
- `logfire_frontend_application` and `logfire_frontend_application_token` are now in Beta instead of experimental. The backing management API is available on Logfire cloud and on self-hosted instances. Needs Logfire v2026-12-01.01 or newer.

## 0.4.2

BUG FIXES:
- Self-hosted `organization` token exchange now uses `project:write_debug_artifacts` instead of the removed `project:write_sourcemaps` scope on Logfire `v2026-12-15.01+` (chart `0.16.6+`), fixing `invalid_scope` fallback that dropped delegated project-bound scopes (`project:gateway_proxy`, `project:read_otlp`, `project:write_otlp`) on newer instances while keeping a legacy fallback tier for `0.16.0`–`0.16.5`.

ENHANCEMENTS:
- Self-hosted `organization` token exchange now also requests `organization:read_gateway`, `organization:write_gateway`, `organization:read_trust_policy`, `organization:write_trust_policy`, and the remaining delegable workload scopes (`organization:auditlog`, `project:read_datasets`, `project:write_datasets`, `project:read_variables`) on Logfire `v2026-12-15.01+`, stepping down cleanly through release scope tiers on older instances. This lets `logfire_api_key` under provider `organization` mint org API keys carrying trust-policy and gateway scopes (and prepares direct `logfire_trust_policy` support once the backend accepts instance-admin exchange tokens on trust policy writes).

## 0.4.1

FEATURES:
- Added `logfire_trust_policy` (Beta) to manage OIDC trust policies (`/api/v1/trust-policies/`), including provider presets (`github`, `gcp`, `aws`, `gitlab`, `spiffe`), generic OIDC issuers, exact-match claims, allowed JWS algorithms, workload token scopes and TTL, AI Gateway per-scope settings, and active state. Requires Logfire `v2026-12-15.01` or newer (Enterprise Cloud or self-hosted) and a direct API key with `organization:read_trust_policy`, `organization:write_trust_policy`, and every scope granted by the policy.

ENHANCEMENTS:
- `logfire_gateway_settings` now reads from `GET /api/v1/gateway/settings/` (allowing `organization:read_gateway` without requiring `organization:read`), with automatic `405` fallback to `GET /api/v1/organization/` on self-hosted instances older than Logfire `v2026-12-09.01`.
- `logfire_read_token` and `logfire_write_token` now read tokens directly via `GET /api/v1/projects/{project_id}/{read,write}-tokens/{token_id}/` instead of listing all project tokens, with automatic latched `405` fallback to list-and-scan on self-hosted instances older than Logfire `v2026-12-09.01`.
- Reworded resource and attribute descriptions to be tool-neutral (removing Terraform-specific and HCL `lifecycle` phrasing) so downstream `pydantic/pulumi-logfire` SDK documentation no longer elides them, and enforced tool-neutral descriptions in `TestSchemaConventions`.

## 0.4.0

BREAKING CHANGES:
- `logfire_gateway_endpoint`: an omitted `routing` means no routing policy. On a Logfire instance with the routing API, the first plan after the upgrade removes each policy that was made in the Logfire UI on an endpoint that Terraform manages. To keep routing in the UI, add `lifecycle { ignore_changes = [routing] }` to the endpoint before you apply. To manage the policy in Terraform, copy it from the plan into `routing`.
- `logfire_organization`: removed the deprecated `billing_email` attribute (deprecated since v0.3.1). Remove `billing_email` from your Terraform configuration before upgrading; existing Terraform state upgrades automatically from schema v0 to v1 and drops `billing_email` cleanly.

FEATURES:
- `logfire_gateway_endpoint` takes an optional `routing` attribute for the Smart routing policy of the endpoint: target groups, CEL rules, a default group, and the group options `balance`, `health`, `circuit_breaker`, and `session_affinity`. Create sends the policy with the endpoint. An update that changes `routing` sends the description, the providers, and the policy in one `PUT` request, so a change of providers and policy has no order. So one apply can move the policy to a new provider and remove the old provider. An update that leaves `routing` unchanged does not send the policy, so it keeps a policy that someone changed in the Logfire UI after the plan. The plan fails when a target names a provider that is not an active entry of `providers`, or when a rule or `default` names an undefined group. For a changed policy, the plan also checks two limits of Logfire: at most 16 groups and at most 16 distinct providers. Logfire checks the 262,144-byte limit on the JSON of the Gateway check at apply time. A policy that an older Logfire editor saved can read as more than 16 groups. Terraform imports and keeps it with no diff while `routing` stays unchanged. If someone changes the policy during an apply, the apply fails, stores nothing, and asks you to apply again. Setting `routing` needs the Gateway routing API on the plan (Growth or Enterprise Cloud). Smart routing is in Early Access on Logfire Cloud (disabled on self-hosted instances, which return `403` when setting `routing`), and group routing health options (`balance`, `health`, `circuit_breaker`, `session_affinity`) have a separate Cloud rollout gate. The provider manages only Smart routing. A refresh or import of an endpoint that uses AI routing fails with an error, so the plan does not remove that policy. Needs Logfire v2026-12-01.01 or newer. An older instance still manages an endpoint without `routing`.

ENHANCEMENTS:
- Generated the Go API client DTOs and `ClientWithResponses` directly from the public Logfire OpenAPI 3.1 schema (`v2026-12-03.01`), modernized the HTTP retry/rate-limit transport, and removed redundant client wrappers across standard CRUD resources.
- Hardened lifecycle safety guards across resources, added auto-discovered Terraform schema/lifecycle convention tests, and migrated all local HTTP test mocks to OpenAPI 3.1 request/response contract validation.

## 0.3.5

FEATURES:
- Added `shim.WithUserAgent` so Go embedders (such as the Pulumi bridge) can set a custom `User-Agent` header on Logfire API requests.

## 0.3.4

FEATURES:
- Added `logfire_gateway_settings` resource to enable or disable the AI Gateway for an organization (`PATCH /api/v1/gateway/settings/`). Works with both a direct organization API key and an `instance:admin` key through the provider `organization` setting. Requires Logfire v2026-11-27.01 or newer on self-hosted instances, or a Growth/Enterprise Cloud plan.

ENHANCEMENTS:
- Scoped the client-side rate limiter per `(host, organization/credential)` instead of globally per host so multi-organization configurations no longer cross-throttle unrelated organizations.
- Preserved upstream error details on `logfire_gateway_provider` requests while redacting write-only credentials from create and update errors.

BUG FIXES:
- Fixed `logfire_frontend_application` reads failing to decode non-JSON 404 responses and ensured keyset pagination stops cleanly on empty or repeated cursors.

## 0.3.3

FEATURES:
- `logfire_gateway_optimization_rule` manages an AI Gateway optimization rule and the complete set of endpoint targets it applies to. It also manages rules installed from the Logfire catalog, and exposes their `source` and `template_slug`. On a catalog rule, only `enabled` and `targets` can change, and the plan fails if the configuration changes another argument. An update that races a concurrent change of the rule is sent again after the `Retry-After` delay, at most three times in all. Import accepts the rule name or UUID. The resource is in Beta. Needs Logfire v2026-11-27.01 or newer, on the Growth, Enterprise Cloud, or self-hosted plan.
- `logfire_gateway_guardrail_connection` manages an AI Gateway connection to a Presidio service. The bearer token is write-only, so Terraform keeps it in state. The provider sends it only when `auth_type`, `bearer_token`, or `base_url` changes, and removes it from error messages. Import accepts the connection name or UUID. Beta. Needs Logfire v2026-11-27.01 or newer.
- `logfire_gateway_prebuilt_guardrail` manages the targets of a prebuilt guardrail template, such as a PII detector. Changing `template_slug` replaces the resource. Import accepts the template slug. Beta. Needs Logfire v2026-11-27.01 or newer.
- `logfire_gateway_regex_guardrail` manages a custom regex guardrail and its targets. Import accepts the guardrail name or UUID. Beta. Needs Logfire v2026-11-27.01 or newer.
- `logfire_gateway_presidio_guardrail` manages a guardrail that detects one Presidio entity type through a `logfire_gateway_guardrail_connection`. Import accepts the guardrail name or UUID. Beta. Needs Logfire v2026-11-27.01 or newer.
- The guardrail resources take optional `sample_messages` or `sample_texts`, the editor samples of the Logfire UI. If you omit them, Terraform leaves the stored samples unchanged.
- The guardrail resources need a plan with the Gateway guardrail API: Growth, Enterprise Cloud, or self-hosted. Writes to `logfire_gateway_guardrail_connection` and `logfire_gateway_presidio_guardrail` also need Presidio guardrails on the plan: Enterprise Cloud or self-hosted. Logfire tests an enabled connection before it stores a create or a change, so an apply fails while Presidio is unreachable.
- `logfire_api_key` and `logfire_gateway_api_key` now work when the provider sets `organization` (self-hosted token exchange). The exchange requests the project-bound pass-on scopes (`project:gateway_proxy`, `project:read_otlp`, `project:write_otlp`, `project:write_sourcemaps`) alongside `organization:create_api_key` and automatically falls back to the base scopes on instances older than Logfire v2026-11-27.01. Needs Logfire v2026-11-27.01 or newer (Helm chart logfire-0.16.0-rc.1 or newer).

## 0.3.2

BUG FIXES:
- `logfire_project`: when the provider uses its API key without an `organization`, a refresh removes a project deleted outside Terraform from state, and destroying it succeeds. Logfire answers 403 for a missing project, so both used to fail. The provider treats the project as deleted only when the key's project list succeeds without it.
- Resources whose ID Logfire assigns handle a missing ID the same way. A refresh treats an empty ID as absent, and an update or delete with a missing ID fails before sending a request and asks you to import the resource. Before, most resources sent the request to a URL with an empty segment.
- `logfire_write_token.token_prefix` is null right after creation instead of an empty string, like `logfire_read_token.token_prefix`. The next refresh fills it in.
- A refused delete of an alert, dashboard, SLO, or token is no longer mistaken for a deleted project.

## 0.3.1

FEATURES:
- The provider takes an `organization` argument, with `LOGFIRE_ORGANIZATION` as the fallback. On a self-hosted instance, one instance-admin API key can then act in any organization through a short-lived token for that organization. Requests for one organization share one token exchange. Without an organization, nothing changes. Needs Logfire v2026-06-25.01 or newer.
- Changing the provider `organization` does not move existing resources. Terraform reads them in the new organization. Keep them on a provider alias for the old organization, or remove them from state with `removed` blocks that set `lifecycle { destroy = false }`. `logfire_api_key` and `logfire_gateway_api_key` fail through an organization, because the exchanged token has no user.
- `logfire_project` takes an optional `organization` that overrides the provider's, and exposes `organization_id`. Moving a project to another existing organization replaces it, which deletes the project with all its data, because Logfire cannot move a project. Set `lifecycle { prevent_destroy = true }` to block that. A new name for the same organization updates in place. Moving a project into an organization that the same apply creates fails, so apply the organization first. A refresh follows an organization rename and removes the project from state after its organization is deleted.
- Organization names must use lowercase letters, numbers, and internal hyphens.
- `logfire_group_mappings` manages the identity-provider group mapping of a self-hosted instance, which only the Helm value `groupOrganizationMapping` could set before. Import an existing mapping with ID `instance`. Destroy stores an empty mapping. The resource conflicts with the Helm value. Needs Logfire v2026-07-22.02 or newer (Helm chart logfire-0.13.36 or newer).

BUG FIXES:
- A 2xx answer with an empty body on a route whose body the provider reads is now an error. A list route that answered this way used to read as an empty list, and a refresh then dropped every resource in it.
- A create that the Logfire public API rate limit refuses is retried after the `Retry-After` delay. The server refuses such a request before handling it, so the retry cannot create a duplicate.

DEPRECATIONS:
- `logfire_organization`: `billing_email` is deprecated and will be removed in v0.4.0. Logfire v2026-10-29.02 and newer no longer store it, so an apply that set it failed. The provider no longer sends it and keeps a configured value only in state. Remove it from your configuration. The next plan then shows a one-time update that changes only state. If an earlier apply failed while setting `billing_email`, check that the tainted organization's `id` matches Logfire, then run `terraform untaint`.

## 0.3.0

BREAKING CHANGES:
- On Logfire instances with managed dashboards enabled, dashboards created or replaced with this provider are locked in the UI and through MCP by default. Set `managed_allow_edits = true` to allow those edits.
- Go embedders that assign `shim.New` to a function value with its former one-argument signature must wrap `shim.New(version)` in a function of that type. `shim.New` now accepts options.

FEATURES:
- `logfire_dashboard` marks dashboards with the tool that manages them. Existing dashboards get the marker on their next update. Go embedders can identify their tool with `shim.WithDashboardManager`.
- `logfire_alert` supports per-occurrence `instance_policy` and grouped `instances_changed` notifications. Grouped notifications require Logfire `v2026-11-13.01` or newer and organization opt-in. New policies set `continuity_runs` from `missing_runs`. Policy edits preserve the stored `continuity_runs` unless it is lower than `missing_runs`.
- `logfire_channel` supports email recipients on plans with that feature. Renaming or deactivating a channel leaves its recipients in place, including after the last recipient unsubscribes.
- Opsgenie channels accept a `base_url` for endpoints such as `https://api.eu.opsgenie.com`. Updates preserve the saved URL when the configuration omits it.

BUG FIXES:
- `logfire_schedule` uses the notification-windows API and falls back to the schedules API on older instances.
- `logfire_frontend_application` retains its identity and browser token after a UI rename. Set `name` to the current Logfire name to adopt it in place. The API is available in Logfire staging environments.
- Each Logfire host has its own request budget. Provider configurations pointing to different instances can run independently.

## 0.2.4

FEATURES:
- `logfire_gateway_spending_limits` and `logfire_gateway_project_spending_limits` manage the daily, weekly, and monthly AI Gateway spending limits of the organization and of a project. The resources own all three windows, so a window you omit has no limit, and destroy removes every limit. Needs Logfire v2026-10-16.01 or newer.
- `logfire_gateway_endpoint` manages an AI Gateway endpoint and the complete set of providers it routes to, with priority, weight, and active settings per provider. Import accepts the endpoint slug or UUID. Needs Logfire v2026-10-29.02 or newer.
- `logfire_gateway_provider`: supports the `azure` and `google-vertex` vendors with a new `endpoint` attribute. For `google-vertex`, `api_key` holds the service account key JSON. Azure needs Logfire v2026-10-19.01 or newer, and Google Vertex needs v2026-10-29.02 or newer. An older self-hosted instance fails these vendors at apply with a 422.

## 0.2.3

SECURITY:
- Build releases with Go 1.27.3 so the provider rejects the compromised eMudhra intermediate certificates (CVE-2026-111943). Upgrade to replace a binary built with Go 1.25.8.

## 0.2.2

BUG FIXES:
- Dashboard definitions accept copied UI JSON and remain stable across import and repeated apply. Equivalent metadata, defaults, references, and numeric representations no longer cause false drift. Integer values retain their precision.
- Dashboard definition updates request layout replacement so the file controls panel positions and visibility. Name-only updates preserve UI placements. Older Logfire APIs can retain layout overrides and cause layout apply errors; see the dashboard resource documentation.
- Create requests no longer retry automatically, including after rate limits or network errors, to avoid duplicate resources after an uncertain response. Check whether the resource was created before retrying or importing it.
- Project and channel updates omit unchanged nullable fields instead of sending `null`.
- Failed follow-up requests during channel and organization creation retain the created ID in state. Terraform marks the resource tainted; after verifying it and resolving the failure, untaint it before applying again to update it without replacement.
- Dashboard updates and deletes reject missing IDs and require explicit import; empty-ID reads retain the observe-before-create behavior used by Crossplane. Dashboard definitions reject JSON `null` instead of panicking.
- Project imports prefer an exact ID match over a matching project name.
- Slack's `include_agent_prompt` uses the backend default on creation and retains the current setting when omitted afterward. Set it to `true` explicitly to re-enable the prompt.

## 0.2.1

- `logfire_alert`: `time_window` and `frequency` accept any duration the API accepts, not only the previous preset list. Equivalent spellings such as `90m` for `1h30m` are kept as written, and the API's one-minute minimum is enforced at plan time.

## 0.2.0

BREAKING CHANGES:

These changes need Logfire v2026-09-23.01 or newer, which sets SLO channels per tier alert and serves the schedules API. Do not upgrade the provider before your Logfire instance has that release (self-hosted: Helm chart `logfire-0.13.47` or newer). On an older release, an SLO create or update that sets `alerts.<tier>.channel_assignments` fails with an error that names this release: the older release ignores `alerts` on SLO writes, so the SLO is saved but its alerts do not notify the configured channels. `logfire_alert.channel_assignments` also works on older releases.

- `logfire_alert`: `channel_ids` is replaced by `channel_assignments`, a set of `{ channel_id, schedule_id }` objects. `schedule_id` is optional. It limits the channel to the windows of a `logfire_schedule`. The provider sends and reads the value 1:1 with the alert API's `channel_assignments`.
- `logfire_slo`: `page_channel_ids` and `ticket_channel_ids` are removed. They are replaced by the `alerts` attribute, keyed by burn-rate tier (`fast`, `medium`, `slow`). Each tier has a writable `channel_assignments`, with the same type as `logfire_alert.channel_assignments`, and the computed `alert_id`, `severity` and `viable` of that tier's alert. Delivery is set per tier, as in the Logfire API: the old attributes set both page alerts at once.
- `logfire_slo`: a change to the channels of an existing SLO now changes its alerts. Before, `page_channel_ids` and `ticket_channel_ids` were sent only at creation: a later change reported success and changed only the Terraform state, so alerts could stay without the configured channels. The provider now sends a configured tier's assignments when they differ from what that alert has, and reads every tier back from its alert. A change made on the Logfire alerts page therefore shows as drift in the next plan, and the next apply writes the configured value back.
- `logfire_slo`: a tier that is not configured is not sent and not managed. The provider reports its current channels in state and never changes them, so you can manage only some tiers without a perpetual diff. To remove every channel of a tier, set its `channel_assignments` to `[]`.

Migration:

1. Upgrade Logfire first, then the provider. No state change or import is necessary: the provider drops the old attributes from state and reads `alerts` from the API on the next refresh.
2. On `logfire_alert`, replace `channel_ids = [a, b]` with `channel_assignments = [{ channel_id = a }, { channel_id = b }]`.
3. On `logfire_slo`, replace `page_channel_ids = [a]` and `ticket_channel_ids = [b]` with:

   ```hcl
   alerts = {
     fast   = { channel_assignments = [{ channel_id = a }] }
     medium = { channel_assignments = [{ channel_id = a }] }
     slow   = { channel_assignments = [{ channel_id = b }] }
   }
   ```

   Put a list that several tiers share in a `local`.
4. Run `terraform plan`. If an SLO's alerts do not have the configured channels (for example because a channel was added to the configuration after the SLO was created), the plan shows an update of that SLO. Apply it to route the alerts.
5. If you worked around the old behaviour by replacing the SLO on every channel change (for example `replace_triggered_by`, or `replaceOnChanges` in Pulumi), remove the workaround. A replacement deletes the SLO's error-budget history.

FEATURES:
- Add the `logfire_schedule` resource for organization-level delivery schedules (`label`, `timezone`, and `windows` of ISO weekdays with `HH:MM` or `HH:MM:SS` start and end times), with import by UUID (the API has no schedule list). Use a schedule as `schedule_id` in a channel assignment on `logfire_alert` or `logfire_slo`. The provider credential needs `organization:read_channel` / `organization:write_channel`.
- `logfire_slo.alerts` reports each tier alert's `viable` flag (false when the tier cannot fire at the target, so the alert is kept but not evaluated). An SLO created before Logfire kept all three tier alerts can have a tier with a null `alert_id`. The provider then plans an update of the SLO, even with no attribute change, and that update creates the missing alert.
- Add `logfire_api_key` resource for unified API keys with any scopes: multi-scope OTLP keys (`project:read_otlp` + `project:write_otlp`), org-wide keys, gateway keys with spend caps, and management keys. Name, description, and gateway claims update in place; scopes, project, and expiry replace the key. The provider credential needs `organization:create_api_key` plus every scope it delegates.
- Add `logfire_gateway_api_key` resource for project-scoped AI Gateway keys (`project:gateway_proxy` scope) with spend caps and cache settings. Not to be confused with `logfire_gateway_provider`, which configures an upstream LLM provider credential.
- Document `logfire_write_token` and `logfire_read_token` as single-scope conveniences over `logfire_api_key`; their behavior is unchanged.
- Add experimental `logfire_frontend_application` and `logfire_frontend_application_token` resources for immutable browser telemetry identities, recoverable restricted tokens, import, and explicit two-phase token rotation. The backing management API is currently enabled only in Logfire staging environments.
- Add `slack-integration` notification channels, posting via the organization's installed Logfire Slack App instead of an incoming-webhook URL. The config takes an `install_id` (the Slack App installation created by connecting Slack in the Logfire UI) and a Slack `channel_id` the bot is a member of, plus an optional `include_agent_prompt` flag for issue notifications. No secret is stored in Terraform state; the backend resolves the installation's bot token at send time.
- Add `histogram_threshold` support to the `logfire_slo` resource: the `metric_aggregation` enum now accepts `histogram_threshold` (a metrics-only bucket-ratio SLI such as "95% of observations under 60s"), and two new optional attributes `threshold` and `comparison` carry the cutoff and its good side. `bad_query` is now optional and unused for that mode; every other mode still requires it. The pairing is validated at plan time, mirroring the API. Requires a Logfire backend that accepts histogram-threshold SLOs.
- Add PagerDuty notification channels with a sensitive Events API v2 `routing_key` and optional `us` or `eu` `region`.
- Add `pagerduty-integration` notification channels, paging through the organization's installed Logfire PagerDuty App instead of a per-channel Events API v2 routing key. The `logfire_pagerduty_service` data source resolves PagerDuty's account subdomain and external service ID to the internal Logfire `install_id` and `service_id` required by the channel. No secret is stored in Terraform state; the backend resolves the service's integration key at send time. The existing `pagerduty` type is unchanged and keeps working.
- Add optional `page_channel_ids` / `ticket_channel_ids` attributes to `logfire_slo` to seed the generated burn-rate alerts' notification channels at creation. Delivery stays alert-owned afterwards; the attributes have no effect on an already-created SLO. Requires a Logfire backend that accepts channel seeding on the public SLO API. Replaced by the per-tier `alerts` attribute (see BREAKING CHANGES).
- Add an experimental `logfire_slo` resource for managing Service Level Objectives. The backing Logfire API is not yet stable, so the resource schema and behavior may change in backwards-incompatible ways.
- Add an optional `environments` attribute (set of strings) to the `logfire_alert` resource to scope the alert query to specific deployment environments. Omitting it (or setting it empty) keeps the current behavior of evaluating against all environments.
- `logfire_gateway_provider` import now accepts the organization-unique slug in addition to the provider UUID, so an import does not require fetching the UUID from the provider list endpoint first.
- Collection endpoints for newer APIs (API keys, Gateway providers, instance organizations) now turn a missing-route 404 into an actionable message naming the minimum Logfire release (and Helm chart where known), plus the instance release when it reports one. The release comes from the `Logfire-Version` response header; a build that reports only an image identity is treated as unknown rather than quoted as a version. The provider docs gained a self-hosted compatibility table listing the minimum release per feature.
- The provider docs gained a "Required scopes" section: a per-resource scope table, the delegation and project-access rules, the two-credential pattern for gateway keys, and fixes for the common credential errors.
- `logfire_channel` import now accepts the channel name (label) in addition to the channel UUID, matching the name-based imports of projects and organizations.
- Document import for `logfire_api_key` and `logfire_gateway_api_key` (UUID, with the list endpoint that exposes it), and state that `logfire_read_token` and `logfire_write_token` do not support import because the API never returns the token again after creation.
- Organization creation and listing now use the `/api/v1/instance/organizations/` endpoints, and organization read, update, and delete use the `/api/v1/organization/` org-context endpoints, authenticating each with a short-lived organization-scoped token exchanged from the provider's admin key at `/api/oauth/token` (RFC 8693); all legacy `/api/v1/organizations/` routes are deprecated server-side. The provider key needs no new scope: `organization:admin` satisfies the exchange, and the exchanged token carries only `organization:read`/`organization:write` for the target organization. Creating and listing organizations require a Logfire backend from 2026-06-03 (v2026-06-03.01) or newer; every other operation, including setting `billing_email` at creation (which performs an org-context update), requires 2026-06-25 (v2026-06-25.01) or newer.

DOCUMENTATION:
- Update the scope guidance for the delegation change that lets an organization-wide key hold and pass on project-bound scopes (`project:gateway_proxy`, `project:read_otlp`, `project:write_otlp`) when it also holds `organization:create_api_key`, so a single organization-wide credential can create gateway keys for any project on Logfire v2026-09-14.01 or newer. The gateway-keys section, scope table, and troubleshooting note now cover both that shape and the project-scoped operator alternative.
- Name the `organization:admin` scope requirement on `logfire_organization` explicitly (created in the admin organization), replacing the vague "special organization scope" wording, and add import instructions by organization name or UUID.

## 0.1.4

BUG FIXES:
- Treat empty resource IDs as absent during `Read`, which fixes Upjet/Crossplane observe-create flows.
- Tolerate parent-project deletion when reading or deleting project-scoped child resources like tokens, alerts, and dashboards.

## 0.1.3

BUG FIXES:
- Preserve configured webhook URLs and Opsgenie auth keys in Terraform state when the Logfire API returns masked channel credentials on create, read, and update.
- Ignore `config.url` during channel import verification because the Logfire API redacts webhook URLs on read.

## 0.1.0

FEATURES:
- Initial release of the Terraform provider for Pydantic Logfire.
- Manage projects, alert channels (webhook and Opsgenie), alerts, dashboards, and read/write tokens.
- Provider configuration via `base_url` and `api_key` fields or `LOGFIRE_BASE_URL`/`LOGFIRE_API_KEY` environment variables.
