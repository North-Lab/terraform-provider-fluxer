provider "fluxer" {
  # Or FLUXER_ENDPOINT and FLUXER_ADMIN_API_KEY in the environment.
  endpoint      = "https://chat.example.com/api"
  admin_api_key = var.fluxer_admin_api_key
}
