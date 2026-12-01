data "fluxer_acls" "all" {}

# Every read-only permission, for an auditor's key.
resource "fluxer_admin_api_key" "auditor" {
  name = "auditor"
  acls = [for a in data.fluxer_acls.all.acls : a if endswith(a, ":view") || endswith(a, ":list")]
}
