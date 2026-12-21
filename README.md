# Terraform Provider for Logfire

Manage [Pydantic Logfire](https://pydantic.dev/logfire) projects, alerting, dashboards, and API tokens with Terraform. The provider is published at `registry.terraform.io/pydantic/logfire`.

## Requirements
- Terraform CLI 1.8 or newer
- A Logfire API key or short-lived OIDC workload JWT (`api_key` argument or `LOGFIRE_API_KEY`)
- A Logfire base URL for self-hosted deployments or OIDC workload JWTs (`base_url` argument or `LOGFIRE_BASE_URL`)

## Quick Start
```hcl
terraform {
  required_providers {
    logfire = {
      source  = "registry.terraform.io/pydantic/logfire"
      version = ">= 0.4.0, < 0.5.0"
    }
  }
}

provider "logfire" {
  # Or set LOGFIRE_API_KEY in the environment.
  # base_url is inferred automatically for Logfire SaaS tokens.
  api_key  = "pylf_v1_..."
}

resource "logfire_project" "prod" {
  name         = "production"
  description  = "Prod observability project"
}

resource "logfire_channel" "alerts" {
  name   = "alerts-webhook"
  # Optional, defaults to true.
  active = true
  config {
    # Also supports "opsgenie" (with `auth_key`).
    type   = "webhook"
    format = "auto"
    url    = "https://hooks.slack.com/services/xxx/yyy/zzz"
  }
}

resource "logfire_alert" "execution_errors" {
  project_id   = logfire_project.prod.id
  name         = "execution-errors"
  query        = <<-SQL
    select
      service_name,
      trace_id,
      otel_status_message as exception_message
    from records
    where deployment_environment = 'prod'
      and span_name = 'Alert execution error occurred'
    order by start_timestamp desc
  SQL
  time_window  = "1h"
  frequency    = "15m"
  channel_assignments = [
    { channel_id = logfire_channel.alerts.id },
  ]
  notify_when  = "has_matches"
  active       = true
}

resource "logfire_dashboard" "prod_overview" {
  project_id = logfire_project.prod.id
  name       = "production-overview"
  slug       = "production-overview"
  # Copy the dashboard JSON from Logfire into dashboard.json without editing it.
  definition = file("${path.module}/dashboard.json")
}

resource "logfire_write_token" "prod_ingest" {
  project_id = logfire_project.prod.id
  # Optional RFC3339 timestamp.
  # expires_at = "2099-12-31T23:59:59Z"
}

output "prod_write_token" {
  description = "Write token for the production project"
  value       = logfire_write_token.prod_ingest.token
  sensitive   = true
}

resource "logfire_read_token" "prod_read" {
  project_id = logfire_project.prod.id
  # Optional RFC3339 timestamp.
  # expires_at = "2099-12-31T23:59:59Z"
}

output "prod_read_token" {
  description = "Read token for the production project"
  value       = logfire_read_token.prod_read.token
  sensitive   = true
}
```

Run `terraform init && terraform apply` to provision Logfire resources.

For Logfire SaaS, the provider infers the API endpoint from the region embedded in the API key and uses `https://logfire-us.pydantic.dev` or `https://logfire-eu.pydantic.dev` automatically. If you set `base_url` or `LOGFIRE_BASE_URL`, that value is used instead. Self-hosted customers should always set `base_url` explicitly.

## Examples
- `examples/main.tf` contains a SaaS-compatible end-to-end setup (project, channel, alert, dashboard, and read/write tokens).
- `examples/self-hosted-organization/main.tf` contains the self-hosted-only `logfire_organization` example.
- `examples/self-hosted-organization-context/main.tf` creates a project and a write token in another organization from one instance-admin key, on a self-hosted instance.

## Dashboards

Save dashboard JSON copied from Logfire to `dashboard.json` and read it with
`file()`, as in the quick start above. To adopt an existing dashboard, follow the
[dashboard import instructions](docs/resources/dashboard.md#import) before applying.

## Importing existing resources
Existing Logfire resources can be imported into Terraform state with
`terraform import` or Terraform `import` blocks. For resources that are easy to
look up by name or slug, prefer the name-based import IDs:

| Resource | Recommended import ID | Example |
| --- | --- | --- |
| `logfire_organization` | `organization-name` | `terraform import logfire_organization.prod "acme"` |
| `logfire_project` | `organization/project-name` | `terraform import logfire_project.prod "acme/prod-logs"` |
| `logfire_alert` | `project-name/alert-name` | `terraform import logfire_alert.errors "prod-logs/error-alert"` |
| `logfire_dashboard` | `project-name/dashboard-slug` | `terraform import logfire_dashboard.overview "prod-logs/prod-overview"` |
| `logfire_channel` | `channel-name` (label) | `terraform import logfire_channel.alerts "alerts-webhook"` |
| `logfire_gateway_provider` | `provider-slug` | `terraform import logfire_gateway_provider.openai "openai"` |
| `logfire_api_key` | API key UUID | `terraform import logfire_api_key.ci "9f9b2f9e-..."` |
| `logfire_gateway_api_key` | API key UUID | `terraform import logfire_gateway_api_key.agents "9f9b2f9e-..."` |
| `logfire_trust_policy` | Trust policy UUID | `terraform import logfire_trust_policy.ci "9f9b2f9e-..."` |
| `logfire_slo` | `project-name/slo-name` | `terraform import logfire_slo.availability "prod-logs/availability"` |

UUID-based import IDs are also supported if you already have the backend IDs,
but most users should not need them. The separators `/`, `,`, and `|` are
accepted for multi-part import IDs.

Importing `logfire_organization` additionally requires the provider credential
to be an API key from the admin organization (the one with the admin panel)
carrying the `organization:admin` scope.

`logfire_read_token` and `logfire_write_token` do not support import: the API
returns the token value only at creation, so an imported token could never
reproduce its secret in state. Recreate a token with Terraform to adopt it.

## Resources & Data Sources

### Organization & Projects
- `logfire_organization` — manage organizations (self-hosted only; requires an API key from the admin organization with the `organization:admin` scope) with default-on deletion protection.
- `logfire_group_mappings` — manage identity-provider group-to-organization role mappings on a self-hosted instance.
- `logfire_project` — manage Logfire projects (including cross-organization provisioning via `organization`).

### Alerting, SLOs & Dashboards
- `logfire_channel` — configure webhook, Opsgenie, PagerDuty, or email notification channels.
- `logfire_alert` — define alerting rules tied to channels and schedules.
- `logfire_schedule` — manage notification windows and quiet-hour schedules.
- `logfire_slo` — define service-level objectives and burn-rate alert routing.
- `logfire_dashboard` — provision dashboards from exported JSON definitions.
- `data.logfire_pagerduty_service` — look up a connected PagerDuty service for channel configuration.

### Access & Tokens
- `logfire_api_key` — issue unified API keys with any scopes (multi-scope, org-wide, or management keys).
- `logfire_trust_policy` — manage OIDC trust policies (Beta) for keyless workload authentication.
- `logfire_write_token` — issue project write tokens for ingesting data (single-scope `project:write_otlp`).
- `logfire_read_token` — issue project read tokens for querying data (single-scope `project:read_otlp`).

### Frontend Monitoring
- `logfire_frontend_application` — manage browser/frontend monitoring applications.
- `logfire_frontend_application_token` — issue and rotate browser ingest tokens for a frontend application.

### AI Gateway
- `logfire_gateway_settings` — enable or disable the AI Gateway for an organization.
- `logfire_gateway_provider` — configure upstream LLM providers (OpenAI, Anthropic, Bedrock, Azure, Google Vertex, etc.).
- `logfire_gateway_endpoint` — configure AI Gateway endpoints, provider pools, and Smart routing policies.
- `logfire_gateway_api_key` — issue project-scoped gateway keys with spend caps and cache settings.
- `logfire_gateway_spending_limits` — manage organization-wide AI Gateway spending limits.
- `logfire_gateway_project_spending_limits` — manage project-level AI Gateway spending limits.
- `logfire_gateway_optimization_rule` — manage AI Gateway prompt/request optimization rules.
- `logfire_gateway_guardrail_connection` — configure external Presidio guardrail connections.
- `logfire_gateway_prebuilt_guardrail` — manage targets for built-in guardrail templates.
- `logfire_gateway_regex_guardrail` — manage custom regex guardrails and targets.
- `logfire_gateway_presidio_guardrail` — manage Presidio entity-detection guardrails and targets.

Generated documentation for every resource and data source lives in `docs/` and publishes to the Terraform Registry.

## Developing
See [CONTRIBUTING.md](CONTRIBUTING.md) for the full local workflow, generated
documentation rules, acceptance test setup, and release checklist.

```bash
make fmt      # format code
make lint     # static checks (requires golangci-lint)
make test     # unit tests
make testacc  # acceptance tests (requires real credentials)
```
`make build` compiles the provider, while `make install` installs it into your local Go bin for use by Terraform.

For local Terraform CLI testing against an unpublished build, use Terraform's
official `dev_overrides` workflow in a temporary CLI config file:

```hcl
provider_installation {
  dev_overrides {
    "pydantic/logfire" = "/path/to/local/provider-dir"
  }
  direct {}
}
```

Then point Terraform at that file for the shell session, for example
`TF_CLI_CONFIG_FILE=/tmp/logfire-dev.tfrc terraform apply`. See the HashiCorp
docs for `dev_overrides` in the CLI configuration file for details.

## License
MPL-2.0 © Pydantic, Inc.
