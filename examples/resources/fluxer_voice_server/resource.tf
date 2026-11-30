variable "livekit_api_secret" {
  type      = string
  sensitive = true
  ephemeral = true # OpenTofu 1.11+: never stored in state or plans
}

resource "fluxer_voice_server" "vps" {
  region_id = fluxer_voice_region.us_east.id
  server_id = "vps-1"
  endpoint  = "wss://voice.example.com"
  api_key   = "fluxer-voice-1"

  # Write-only: sent to Fluxer, never stored. Bump the version to send a new secret.
  api_secret_wo         = var.livekit_api_secret
  api_secret_wo_version = "1"

  public_ipv4 = "203.0.113.7"
  notes       = "Managed by OpenTofu"
}
