resource "fluxer_instance_registration" "this" {
  mode                  = "approval"
  allowed_email_domains = ["example.com"]
}
