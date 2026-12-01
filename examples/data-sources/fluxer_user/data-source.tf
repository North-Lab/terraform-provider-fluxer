# The account the provider's admin API key belongs to.
data "fluxer_user" "me" {}

data "fluxer_user" "someone" {
  id = "1234567890123456789"
}
