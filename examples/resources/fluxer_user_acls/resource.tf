# A moderator who can review reports and look users up, and nothing else.
resource "fluxer_user_acls" "moderator" {
  user_id = "1234567890123456789"
  acls    = ["report:view", "report:resolve", "user:lookup"]
}
