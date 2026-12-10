resource "logfire_variable" "example" {
  project_id  = logfire_project.example.id
  name        = "feature_rollout_config"
  description = "Controls feature rollout behavior without clobbering live rollout weights."
  external    = false
  aliases     = ["legacy_feature_rollout"]
  example     = jsonencode({ enabled = true, max_retries = 3 })

  json_schema = jsonencode({
    type = "object"
    properties = {
      enabled = {
        type = "boolean"
      }
      max_retries = {
        type = "integer"
      }
    }
    required = ["enabled"]
  })
}
