# A key for another OpenTofu stack, limited to what it manages.
resource "fluxer_admin_api_key" "voice" {
  name = "opentofu-voice"
  acls = [
    "voice:region:list", "voice:region:create", "voice:region:update", "voice:region:delete",
    "voice:server:list", "voice:server:create", "voice:server:update", "voice:server:delete",
  ]
}

output "voice_admin_api_key" {
  value     = fluxer_admin_api_key.voice.key
  sensitive = true
}
