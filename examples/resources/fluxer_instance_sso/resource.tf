variable "sso_client_secret" {
  type      = string
  sensitive = true
  ephemeral = true # OpenTofu 1.11+: never stored in state or plans
}

resource "fluxer_instance_sso" "this" {
  enabled        = true
  display_name   = "Pocket ID"
  issuer         = "https://id.example.com"
  client_id      = "fluxer"
  auto_provision = true

  # Write-only: sent to Fluxer, never stored. Bump the version to send a new secret.
  client_secret_wo         = var.sso_client_secret
  client_secret_wo_version = "1"
}

# The callback URL to register with the provider.
output "sso_redirect_uri" {
  value = fluxer_instance_sso.this.redirect_uri
}
