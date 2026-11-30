variable "smtp_password" {
  type      = string
  sensitive = true
  ephemeral = true
}

resource "fluxer_instance_email" "this" {
  delivery   = "smtp"
  from_email = "chat@example.com"
  from_name  = "Example Chat"

  # Only the fields you set are managed: the others keep Fluxer's values.
  smtp = {
    host     = "smtp.example.com"
    port     = 587
    username = "chat@example.com"
    tls_mode = "starttls"
  }

  smtp_password_wo         = var.smtp_password
  smtp_password_wo_version = "1"
}
