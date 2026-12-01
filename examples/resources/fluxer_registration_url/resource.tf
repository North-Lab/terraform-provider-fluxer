resource "fluxer_registration_url" "friends" {
  label             = "Friends"
  max_uses          = 20
  approval_required = true
  expires_at        = "2027-06-01T00:00:00Z"
}

output "friends_signup_link" {
  value     = fluxer_registration_url.friends.url
  sensitive = true
}
