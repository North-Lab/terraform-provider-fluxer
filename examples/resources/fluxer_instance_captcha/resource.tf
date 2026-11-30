resource "fluxer_instance_captcha" "this" {
  captcha_provider = "altcha" # the API's `provider`, renamed: `provider` is reserved
  cost             = 6000
}
