resource "fluxer_instance_notice" "maintenance" {
  message   = "Maintenance on Saturday from 10:00 UTC; calls may drop for a few minutes."
  url       = "https://status.example.com"
  starts_at = "2026-12-01T00:00:00Z"
  ends_at   = "2026-12-05T12:00:00Z"
}
