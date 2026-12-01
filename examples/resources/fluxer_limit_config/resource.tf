# Only what differs from Fluxer's defaults.
resource "fluxer_limit_config" "this" {
  trait_definitions = ["trusted"]

  rules = {
    # Built-in rule: every key not listed keeps Fluxer's default.
    default = {
      limits = {
        max_guilds               = 100
        max_attachment_file_size = 104857600 # 100 MiB
      }
    }

    # A custom rule for users given the "trusted" trait in the admin panel.
    trusted = {
      traits = ["trusted"]
      limits = {
        max_guilds           = 400
        feature_guild_create = 1
      }
    }
  }
}
