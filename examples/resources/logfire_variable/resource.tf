resource "logfire_project" "example" {
  name = "my-app"
}

resource "logfire_variable" "checkout_config" {
  project_id  = logfire_project.example.id
  name        = "checkout_config"
  description = "Checkout feature configuration and targeting rules."
  external    = true
  aliases     = ["legacy_checkout_config"]

  json_schema = jsonencode({
    type = "object"
    properties = {
      enabled = { type = "boolean" }
      retries = { type = "integer" }
    }
    required = ["enabled"]
  })

  rollout = {
    labels        = {}
    latest_weight = 1.0
  }

  overrides = [
    {
      name        = "Internal QA traffic"
      description = "Route internal QA traffic directly to the latest version."
      conditions = [
        {
          value_equals = {
            attribute = "env"
            value     = jsonencode("qa")
          }
        },
        {
          value_matches_regex = {
            attribute = "email"
            pattern   = "^.+@example\\.com$"
          }
        },
      ]
      rollout = {
        labels        = {}
        latest_weight = 1.0
      }
    },
  ]
}
