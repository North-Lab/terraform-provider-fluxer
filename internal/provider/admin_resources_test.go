package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func apiKeyConfig(endpoint, name, acls, extra string) string {
	return providerBlock(endpoint) + fmt.Sprintf(`
resource "fluxer_admin_api_key" "this" {
  name = %q
  acls = [%s]
  %s
}
`, name, acls, extra)
}

func TestAdminAPIKey(t *testing.T) {
	f, srv := newFakeFluxer(t)
	const res = "fluxer_admin_api_key.this"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			var n int
			f.withLock(func() { n = len(f.apiKeys) })
			if n != 0 {
				return fmt.Errorf("%d keys left after destroy", n)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config:      apiKeyConfig(srv.URL, "tofu", `"instance:config:view", "not:an:acl"`, ""),
				ExpectError: regexp.MustCompile(`value must be one of`),
			},
			{
				Config: apiKeyConfig(srv.URL, "tofu", `"instance:config:view", "instance:config:update"`, "expires_in_days = 30"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "id", "key1"),
					resource.TestCheckResourceAttr(res, "key", "fluxer-admin-secret-key1"),
					resource.TestCheckResourceAttr(res, "acls.#", "2"),
					resource.TestCheckResourceAttr(res, "expires_at", "2027-01-31T00:00:00.000Z"),
					resource.TestCheckResourceAttr(res, "created_by_user_id", "1000"),
				),
			},
			// Renaming and changing ACLs update the key in place and keep the key.
			{
				Config: apiKeyConfig(srv.URL, "tofu-renamed", `"instance:config:view"`, "expires_in_days = 30"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(res, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "id", "key1"),
					resource.TestCheckResourceAttr(res, "key", "fluxer-admin-secret-key1"),
					resource.TestCheckResourceAttr(res, "name", "tofu-renamed"),
					checkFake(func() error {
						if got := fmt.Sprint(f.apiKey("key1")["acls"]); got != "[instance:config:view]" {
							return fmt.Errorf("acls = %s", got)
						}
						return nil
					}),
				),
			},
			// Drift in the ACLs is put back.
			{
				PreConfig: func() { f.withLock(func() { f.apiKeys["key1"]["acls"] = []any{"*"} }) },
				Config:    apiKeyConfig(srv.URL, "tofu-renamed", `"instance:config:view"`, "expires_in_days = 30"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(res, plancheck.ResourceActionUpdate)},
				},
			},
			// A new expiry replaces the key.
			{
				Config: apiKeyConfig(srv.URL, "tofu-renamed", `"instance:config:view"`, "expires_in_days = 60"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(res, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "id", "key2"),
					resource.TestCheckResourceAttr(res, "key", "fluxer-admin-secret-key2"),
				),
			},
			// Revoked in the panel: made again.
			{
				PreConfig: func() { f.withLock(func() { delete(f.apiKeys, "key2") }) },
				Config:    apiKeyConfig(srv.URL, "tofu-renamed", `"instance:config:view"`, "expires_in_days = 60"),
				Check:     resource.TestCheckResourceAttr(res, "id", "key3"),
			},
			{
				ResourceName:            res,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"key", "expires_in_days"},
			},
		},
	})
}

func regURLConfig(endpoint, body string) string {
	return providerBlock(endpoint) + `
resource "fluxer_registration_url" "this" {
` + body + `
}
`
}

func TestRegistrationURL(t *testing.T) {
	f, srv := newFakeFluxer(t)
	const res = "fluxer_registration_url.this"
	v1 := `
  label             = "Friends"
  max_uses          = 20
  approval_required = true
  expires_at        = "2027-06-01T00:00:00Z"
  invite_code       = "TvngoTnd"
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		// Destroy revokes the link and takes it off the list. (reg2, revoked in the
		// panel, stays listed as revoked, as it would in Fluxer.)
		CheckDestroy: func(*terraform.State) error {
			if n := f.registrationURLCount(); n != 1 || f.registrationURL("reg2") == nil {
				return fmt.Errorf("%d links listed after destroy, want only the revoked reg2", n)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: regURLConfig(srv.URL, v1),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "id", "reg1"),
					resource.TestCheckResourceAttr(res, "url", "https://chat.example.com/register/code-reg1"),
					resource.TestCheckResourceAttr(res, "code", "code-reg1"),
					resource.TestCheckResourceAttr(res, "expires_at", "2027-06-01T00:00:00Z"),
					resource.TestCheckResourceAttr(res, "use_count", "0"),
					checkFake(func() error {
						if got := f.registrationURL("reg1")["expires_at"]; got != "2027-06-01T00:00:00.000Z" {
							return fmt.Errorf("stored expires_at = %v", got)
						}
						return nil
					}),
				),
			},
			// Uses don't show as a change.
			{
				PreConfig: func() { f.withLock(func() { f.registrationURLUnlocked("reg1")["use_count"] = 3 }) },
				Config:    regURLConfig(srv.URL, v1),
				PlanOnly:  true,
			},
			// A new label changes in place and keeps the link.
			{
				Config: regURLConfig(srv.URL, `
  label             = "Family"
  max_uses          = 20
  approval_required = true
  expires_at        = "2027-06-01T00:00:00Z"
  invite_code       = "TvngoTnd"
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(res, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "id", "reg1"),
					resource.TestCheckResourceAttr(res, "url", "https://chat.example.com/register/code-reg1"),
					resource.TestCheckResourceAttr(res, "use_count", "3"),
					checkFake(func() error {
						if got := f.registrationURL("reg1")["label"]; got != "Family" {
							return fmt.Errorf("label = %v", got)
						}
						return nil
					}),
				),
			},
			// Anything else makes a new link; the old one is revoked and removed.
			{
				Config: regURLConfig(srv.URL, `
  label    = "Family"
  max_uses = 5
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(res, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "id", "reg2"),
					resource.TestCheckResourceAttr(res, "approval_required", "false"),
					resource.TestCheckNoResourceAttr(res, "expires_at"),
					checkFake(func() error {
						if f.registrationURL("reg1") != nil {
							return fmt.Errorf("the old link is still listed")
						}
						return nil
					}),
				),
			},
			// Revoked in the panel: made again.
			{
				PreConfig: func() {
					f.withLock(func() { f.registrationURLUnlocked("reg2")["revoked_at"] = "2027-01-03T00:00:00.000Z" })
				},
				Config: regURLConfig(srv.URL, `
  label    = "Family"
  max_uses = 5
`),
				Check: resource.TestCheckResourceAttr(res, "id", "reg3"),
			},
			{
				ResourceName:            res,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"url", "code"},
			},
		},
	})
}

func TestUserACLsAndDataSources(t *testing.T) {
	f, srv := newFakeFluxer(t)
	const res = "fluxer_user_acls.mod"
	config := func(acls string) string {
		return providerBlock(srv.URL) + fmt.Sprintf(`
data "fluxer_acls" "all" {}
data "fluxer_user" "me" {}
data "fluxer_user" "mod" {
  id = "2000"
}

resource "fluxer_user_acls" "mod" {
  user_id = data.fluxer_user.mod.id
  acls    = [%s]
}
`, acls)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			var got string
			f.withLock(func() { got = fmt.Sprint(f.users["2000"]["acls"]) })
			if got != "[]" {
				return fmt.Errorf("acls after destroy = %s, want none", got)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config(`"instance:config:view", "audit_log:view"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.fluxer_acls.all", "acls.#", fmt.Sprint(len(adminACLs()))),
					resource.TestCheckResourceAttr("data.fluxer_user.me", "id", "1000"),
					resource.TestCheckResourceAttr("data.fluxer_user.me", "username", "admin"),
					resource.TestCheckTypeSetElemAttr("data.fluxer_user.me", "acls.*", "*"),
					resource.TestCheckNoResourceAttr("data.fluxer_user.me", "global_name"),
					resource.TestCheckResourceAttr("data.fluxer_user.mod", "global_name", "Moderator"),
					noSecretInState("mod@example.com"),
					noSecretInState("192.0.2.2"),
					resource.TestCheckResourceAttr(res, "id", "2000"),
					resource.TestCheckResourceAttr(res, "acls.#", "2"),
				),
			},
			// ACLs added in the panel are removed.
			{
				PreConfig: func() {
					f.withLock(func() { f.users["2000"]["acls"] = []any{"instance:config:view", "audit_log:view", "*"} })
				},
				Config: config(`"instance:config:view", "audit_log:view"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(res, plancheck.ResourceActionUpdate)},
				},
				Check: checkFake(func() error {
					var n int
					f.withLock(func() { a, _ := f.users["2000"]["acls"].([]any); n = len(a) })
					if n != 2 {
						return fmt.Errorf("%d ACLs, want 2", n)
					}
					return nil
				}),
			},
			{
				ResourceName:      res,
				ImportState:       true,
				ImportStateId:     "2000",
				ImportStateVerify: true,
			},
		},
	})
}
