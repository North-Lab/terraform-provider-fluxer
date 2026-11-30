resource "fluxer_instance_branding" "this" {
  product_name    = "Example Chat"
  theme_color     = "#5865f2"
  status_page_url = "https://status.example.com"
  trusted_domains = ["example.com", "docs.example.com"]
}
