package provider

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func providerBlock(endpoint string) string {
	return fmt.Sprintf(`
provider "fluxer" {
  endpoint      = %q
  admin_api_key = "test-admin-key"
}
`, endpoint)
}

func ssoConfig(endpoint, secret, version string) string {
	return providerBlock(endpoint) + fmt.Sprintf(`
resource "fluxer_instance_sso" "this" {
  issuer          = "https://id.example.com"
  client_id       = "fluxer"
  allowed_domains = ["example.com"]
  button_label    = "Sign in with Pocket ID"

  client_secret_wo         = %q
  client_secret_wo_version = %q
}
`, secret, version)
}

// checkFake runs a check against the fake API.
func checkFake(fn func() error) resource.TestCheckFunc {
	return func(*terraform.State) error { return fn() }
}

// sameJSON compares a request body with what it should be, through JSON.
func sameJSON(got any, want string) error {
	var w any
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		return err
	}
	g, _ := json.Marshal(got)
	var gn any
	_ = json.Unmarshal(g, &gn)
	if !reflect.DeepEqual(gn, w) {
		return fmt.Errorf("request body\n got: %s\nwant: %s", g, want)
	}
	return nil
}

func TestInstanceSSO(t *testing.T) {
	f, srv := newFakeFluxer(t)
	const res = "fluxer_instance_sso.this"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		// Destroying leaves the configuration alone.
		CheckDestroy: func(*terraform.State) error {
			if got := f.configValue("sso.issuer"); got != "https://id.example.com" {
				return fmt.Errorf("issuer after destroy = %v, want it kept", got)
			}
			return nil
		},
		Steps: []resource.TestStep{
			// Only the configured fields (and the secret) are sent; the rest shows in state.
			{
				Config: ssoConfig(srv.URL, "secret-one", "1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "id", "sso"),
					resource.TestCheckResourceAttr(res, "issuer", "https://id.example.com"),
					resource.TestCheckResourceAttr(res, "display_name", "Pocket ID"),
					resource.TestCheckResourceAttr(res, "auto_provision", "true"),
					resource.TestCheckResourceAttr(res, "redirect_uri", "https://chat.example.com/api/v1/sso/callback"),
					resource.TestCheckResourceAttr(res, "client_secret_set", "true"),
					resource.TestCheckNoResourceAttr(res, "client_secret_wo"),
					noSecretInState("secret-one"),
					checkFake(func() error {
						if got := f.configSecret("sso.client_secret"); got != "secret-one" {
							return fmt.Errorf("secret = %q", got)
						}
						return sameJSON(f.lastPatch(), `{"sso": {
							"issuer": "https://id.example.com", "client_id": "fluxer",
							"allowed_domains": ["example.com"], "button_label": "Sign in with Pocket ID",
							"client_secret": "secret-one"}}`)
					}),
				),
			},
			// Drift in a managed field is put back; an unmanaged one is left as it is,
			// and the secret isn't sent again.
			{
				PreConfig: func() {
					f.setConfig("sso.issuer", "https://elsewhere.example.com")
					f.setConfig("sso.display_name", "Changed in the panel")
				},
				Config: ssoConfig(srv.URL, "secret-one", "1"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(res, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "display_name", "Changed in the panel"),
					checkFake(func() error {
						if got := f.configValue("sso.issuer"); got != "https://id.example.com" {
							return fmt.Errorf("issuer = %v", got)
						}
						return sameJSON(f.lastPatch(), `{"sso": {
							"issuer": "https://id.example.com", "client_id": "fluxer",
							"allowed_domains": ["example.com"], "button_label": "Sign in with Pocket ID"}}`)
					}),
				),
			},
			// A new version sends the new secret.
			{
				Config: ssoConfig(srv.URL, "secret-two", "2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					noSecretInState("secret-two"),
					checkFake(func() error {
						if got := f.configSecret("sso.client_secret"); got != "secret-two" {
							return fmt.Errorf("secret = %q", got)
						}
						return nil
					}),
				),
			},
			// A new secret without a new version changes nothing.
			{
				Config:   ssoConfig(srv.URL, "secret-three", "2"),
				PlanOnly: true,
			},
			{
				ResourceName:            res,
				ImportState:             true,
				ImportStateId:           "anything",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"client_secret_wo_version"},
			},
		},
	})
}

func nestedConfig(endpoint, host string) string {
	return providerBlock(endpoint) + fmt.Sprintf(`
resource "fluxer_instance_email" "this" {
  delivery   = "smtp"
  from_email = "chat@example.com"
  smtp = {
    host     = %q
    username = "fluxer"
  }
  smtp_password_wo         = "smtp-secret"
  smtp_password_wo_version = "1"
}

resource "fluxer_instance_media" "this" {
  attachment_decay = {
    max_lifetime_days = 90
  }
}

resource "fluxer_instance_captcha" "this" {
  captcha_provider = "altcha"
  cost             = 6000
}

resource "fluxer_instance_gif" "this" {
  klipy_api_key_wo = "klipy-secret"
}
`, host)
}

func TestInstanceNestedSections(t *testing.T) {
	f, srv := newFakeFluxer(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: nestedConfig(srv.URL, "smtp.example.com"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fluxer_instance_email.this", "id", "integrations.email"),
					resource.TestCheckResourceAttr("fluxer_instance_email.this", "smtp.port", "587"),
					resource.TestCheckResourceAttr("fluxer_instance_email.this", "smtp.tls_mode", "starttls"),
					resource.TestCheckResourceAttr("fluxer_instance_email.this", "smtp_password_set", "true"),
					resource.TestCheckResourceAttr("fluxer_instance_media.this", "attachment_decay.min_size_mb", "5"),
					resource.TestCheckResourceAttr("fluxer_instance_media.this", "attachment_decay.max_lifetime_days", "90"),
					resource.TestCheckResourceAttr("fluxer_instance_captcha.this", "captcha_provider", "altcha"),
					resource.TestCheckResourceAttr("fluxer_instance_gif.this", "klipy_api_key_set", "true"),
					noSecretInState("smtp-secret"),
					noSecretInState("klipy-secret"),
					checkFake(func() error {
						checks := map[string]any{
							"integrations.email.smtp.host":             "smtp.example.com",
							"integrations.email.smtp.port":             587,        // untouched
							"integrations.email.smtp.tls_mode":         "starttls", // untouched
							"media.attachment_decay.min_size_mb":       5,          // untouched
							"media.attachment_decay.max_lifetime_days": 90,
							"captcha.provider":                         "altcha",
							"captcha.cost":                             6000,
							"captcha.max_counter":                      1000000, // untouched
							"integrations.email.effective_delivery":    "off",   // read-only, untouched
							"media.attachment_decay.effective.enabled": true,
							"integrations.gif.klipy_api_key_set":       true,
							"integrations.email.smtp.password_set":     true,
							"sso.display_name":                         "Pocket ID", // another section, untouched
						}
						for p, want := range checks {
							if got := f.configValue(p); fmt.Sprint(got) != fmt.Sprint(want) {
								return fmt.Errorf("%s = %#v, want %#v", p, got, want)
							}
						}
						if got := f.configSecret("integrations.email.smtp.password"); got != "smtp-secret" {
							return fmt.Errorf("smtp password = %q", got)
						}
						return nil
					}),
				),
			},
			// A change inside a nested object sends only the configured fields.
			{
				Config: nestedConfig(srv.URL, "mail.example.com"),
				Check: checkFake(func() error {
					return sameJSON(f.lastPatch(), `{"integrations": {"email": {
						"delivery": "smtp", "from_email": "chat@example.com",
						"smtp": {"host": "mail.example.com", "username": "fluxer"}}}}`)
				}),
			},
		},
	})
}

// The notice: Fluxer respells the times with milliseconds (no diff for that), and
// destroying the resource removes the notice.
func TestInstanceNotice(t *testing.T) {
	f, srv := newFakeFluxer(t)
	config := providerBlock(srv.URL) + `
resource "fluxer_instance_notice" "this" {
  message   = "Maintenance on Saturday"
  starts_at = "2026-12-01T00:00:00Z"
  ends_at   = "2026-12-05T12:00:00Z"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if n := f.configValue("notice"); n != nil {
				return fmt.Errorf("notice after destroy = %v, want none", n)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fluxer_instance_notice.this", "starts_at", "2026-12-01T00:00:00Z"),
					checkFake(func() error {
						if got := f.configValue("notice.starts_at"); got != "2026-12-01T00:00:00.000Z" {
							return fmt.Errorf("stored starts_at = %v", got)
						}
						return nil
					}),
				),
			},
			{Config: config, PlanOnly: true}, // a refresh sees no change either
		},
	})
}
