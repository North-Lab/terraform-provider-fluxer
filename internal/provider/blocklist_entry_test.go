package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestBlocklistEntryValidation(t *testing.T) {
	_, srv := newFakeFluxer(t)
	cases := map[string]string{
		`list_type = "email"
  value = "spam@example.com"
  severity = 3`: `don't store severity`,
		`list_type = "profile-substring"
  value = "admin"`: `needs a scope`,
		`list_type = "phrase"
  value = "buy now"
  scope = "bio"`: `Only profile-substring entries have a scope`,
		`list_type = "nope"
  value = "x"`: `value must be one of`,
	}
	for body, want := range cases {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testProviderFactories,
			Steps: []resource.TestStep{{
				Config:      providerBlock(srv.URL) + "resource \"fluxer_blocklist_entry\" \"x\" {\n  " + body + "\n}\n",
				ExpectError: regexp.MustCompile(want),
			}},
		})
	}
}

func TestBlocklistEntry(t *testing.T) {
	f, srv := newFakeFluxer(t)
	// Fill the url-domain list past one page so finding an entry has to page.
	f.withLock(func() {
		f.blocks["url-domain"] = map[string]map[string]any{}
		for i := range 450 {
			v := fmt.Sprintf("filler%03d.example", i)
			f.blocks["url-domain"][v] = map[string]any{"value": v, "scope": nil, "category": "manual", "severity": 2,
				"source_url": nil, "notes": nil, "content_type": nil, "match_subdomains": true, "reason": nil,
				"expires_at": nil, "created_at": nil}
		}
	})
	config := func(domainExtra string) string {
		return providerBlock(srv.URL) + `
resource "fluxer_blocklist_entry" "domain" {
  list_type = "url-domain"
  value     = "Scam-Shop.Example."
  notes     = "phishing"
` + domainExtra + `
}

resource "fluxer_blocklist_entry" "ip" {
  list_type      = "ip"
  value          = "198.51.100.7/32"
  duration_hours = 48
}

resource "fluxer_blocklist_entry" "name" {
  list_type = "profile-substring"
  scope     = "username"
  value     = "official-support"
  reason    = "impersonation"
}
`
	}
	const dom = "fluxer_blocklist_entry.domain"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			for _, k := range [][2]string{{"url-domain", "scam-shop.example"}, {"ip", "198.51.100.7"}, {"profile-substring/username", "official-support"}} {
				if f.blockEntry(k[0], k[1]) != nil {
					return fmt.Errorf("%s %s left after destroy", k[0], k[1])
				}
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(dom, "value", "Scam-Shop.Example."),
					resource.TestCheckResourceAttr(dom, "stored_value", "scam-shop.example"),
					resource.TestCheckResourceAttr(dom, "id", "url-domain/scam-shop.example"),
					resource.TestCheckResourceAttr(dom, "category", "manual"),
					resource.TestCheckResourceAttr(dom, "severity", "2"),
					resource.TestCheckResourceAttr(dom, "match_subdomains", "true"),
					resource.TestCheckNoResourceAttr(dom, "reason"),
					resource.TestCheckResourceAttr("fluxer_blocklist_entry.ip", "stored_value", "198.51.100.7"),
					resource.TestCheckResourceAttr("fluxer_blocklist_entry.ip", "expires_at", "2027-01-03T00:00:00.000Z"),
					resource.TestCheckResourceAttr("fluxer_blocklist_entry.name", "id", "profile-substring/username/official-support"),
				),
			},
			// A stored field changes in place, and the PATCH keeps the fields not configured.
			{
				Config: config(`  severity = 3`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(dom, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(dom, "created_at", "2027-02-01T00:00:00.000Z"), checkFake(func() error {
					e := f.blockEntry("url-domain", "scam-shop.example")
					if e["created_at"] != "2027-02-01T00:00:00.000Z" {
						return fmt.Errorf("the fake didn't renew created_at")
					}
					if fmt.Sprint(e["severity"]) != "3" || e["notes"] != "phishing" || e["match_subdomains"] != true || e["category"] != "manual" {
						return fmt.Errorf("entry after update = %v", e)
					}
					return nil
				})),
			},
			// Removed in the panel: added again.
			{
				PreConfig: func() { f.withLock(func() { delete(f.blocks["ip"], "198.51.100.7") }) },
				Config:    config(`  severity = 3`),
				Check: checkFake(func() error {
					if f.blockEntry("ip", "198.51.100.7") == nil {
						return fmt.Errorf("ip entry not added again")
					}
					return nil
				}),
			},
			{
				ResourceName:            dom,
				ImportState:             true,
				ImportStateId:           "url-domain/scam-shop.example",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"value"},
			},
			{
				ResourceName:      "fluxer_blocklist_entry.name",
				ImportState:       true,
				ImportStateId:     "profile-substring/username/official-support",
				ImportStateVerify: true,
			},
		},
	})
}
