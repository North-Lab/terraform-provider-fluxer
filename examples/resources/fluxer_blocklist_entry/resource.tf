resource "fluxer_blocklist_entry" "phishing" {
  list_type = "url-domain"
  value     = "scam-shop.example"
  severity  = 3
  notes     = "Phishing for logins, reported 2027-01-04"
}

# Every address at a disposable mail provider.
resource "fluxer_blocklist_entry" "disposable_mail" {
  for_each  = toset(["@mailinator.example", "@trashmail.example"])
  list_type = "email"
  value     = each.key
}

resource "fluxer_blocklist_entry" "impersonation" {
  list_type = "profile-substring"
  scope     = "username"
  value     = "official-support"
  reason    = "Impersonating staff"
}
