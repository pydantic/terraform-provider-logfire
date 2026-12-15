# Trust GitHub Actions workflows from a specific repository to send OTLP data
# to a single Logfire project.
resource "logfire_trust_policy" "github_actions" {
  name              = "github-actions-ci"
  project_id        = logfire_project.example.id
  identity_provider = "github"

  claims = {
    repository          = "acme/api"
    repository_owner_id = "12345678"
    ref                 = "refs/heads/main"
  }

  scopes            = ["project:write_otlp"]
  token_ttl_seconds = 1800
}

# Trust a generic OIDC issuer with AI Gateway spending caps.
resource "logfire_trust_policy" "workload_gateway" {
  name       = "prod-gateway-workload"
  project_id = logfire_project.example.id
  issuer     = "https://oidc.example.com"

  claims = {
    sub = "system:serviceaccount:prod:assistant"
  }

  allowed_algorithms = ["RS256", "ES256"]
  scopes             = ["project:gateway_proxy"]

  gateway = {
    spending_limit_daily   = 50
    spending_limit_monthly = 500
    cache_enabled          = true
  }
}
