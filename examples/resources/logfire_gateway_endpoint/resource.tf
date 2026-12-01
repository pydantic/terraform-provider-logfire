resource "logfire_gateway_endpoint" "default" {
  slug        = "default"
  description = "Prefer OpenAI and fall back to Anthropic."

  providers = [
    {
      provider_id = logfire_gateway_provider.openai.id
      priority    = 10
    },
    {
      provider_id = logfire_gateway_provider.anthropic.id
    },
  ]
}

# Smart routing: a rule sends streaming requests to the premium group, and the
# standard group serves every other request. A group does not convert between
# request formats, so the premium group falls back from OpenAI to Azure OpenAI,
# which takes the same OpenAI request format.
resource "logfire_gateway_endpoint" "chat" {
  slug = "chat"

  providers = [
    { provider_id = logfire_gateway_provider.openai.id },
    { provider_id = logfire_gateway_provider.azure_openai.id },
  ]

  routing = {
    strategy = "smart"
    groups = {
      premium = {
        description = "Hard questions"
        targets = [
          { provider_id = logfire_gateway_provider.openai.id, model = "gpt-5" },
          { provider_id = logfire_gateway_provider.azure_openai.id, model = "gpt-5" },
        ]
      }
      standard = {
        targets = [{ provider_id = logfire_gateway_provider.openai.id }]
      }
    }
    rules = [
      { id = "streaming", when = "request.stream", group = "premium" },
    ]
    default = "standard"
  }
}
