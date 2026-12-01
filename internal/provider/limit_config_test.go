package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestLimitConfig(t *testing.T) {
	f, srv := newFakeFluxer(t)
	const res = "fluxer_limit_config.this"
	config := func(body string) string {
		return providerBlock(srv.URL) + "resource \"fluxer_limit_config\" \"this\" {\n" + body + "\n}\n"
	}
	v1 := `
  trait_definitions = ["trusted"]
  rules = {
    default = {
      limits = { max_guilds = 50, max_bookmarks = 300 }
    }
    trusted = {
      traits = ["trusted"]
      limits = { max_guilds = 400, feature_guild_create = 1 }
    }
  }
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		// Destroy resets the configuration to the defaults.
		CheckDestroy: func(*terraform.State) error {
			if f.limitRule("trusted") != nil {
				return fmt.Errorf("custom rule left after destroy")
			}
			l, _ := f.limitRule("default")["limits"].(map[string]any)
			if got := fmt.Sprint(l["max_guilds"]); got != "200" {
				return fmt.Errorf("default max_guilds after destroy = %s, want 200", got)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config:      config(`rules = { default = { limits = { max_gilds = 1 } } }`),
				ExpectError: regexp.MustCompile(`value must be one of`),
			},
			// Only the overrides show in state; very_large_guild, unchanged, stays out. A
			// value written equal to its default (max_bookmarks) stays put.
			{
				Config: config(v1),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "id", "limit-config"),
					resource.TestCheckResourceAttr(res, "rules.%", "2"),
					resource.TestCheckResourceAttr(res, "rules.default.limits.%", "2"),
					resource.TestCheckResourceAttr(res, "rules.default.limits.max_guilds", "50"),
					resource.TestCheckResourceAttr(res, "rules.default.limits.max_bookmarks", "300"),
					resource.TestCheckResourceAttr(res, "rules.trusted.limits.%", "2"),
					resource.TestCheckResourceAttr(res, "rules.trusted.traits.0", "trusted"),
					resource.TestCheckNoResourceAttr(res, "rules.trusted.guild_features"),
					checkFake(func() error {
						l, _ := f.limitRule("default")["limits"].(map[string]any)
						if fmt.Sprint(l["max_guilds"]) != "50" || fmt.Sprint(l["max_guild_members"]) != "1e+06" {
							return fmt.Errorf("default limits = %v", l)
						}
						if f.limitRule("very_large_guild") == nil {
							return fmt.Errorf("very_large_guild missing")
						}
						return nil
					}),
				),
			},
			{Config: config(v1), PlanOnly: true},
			// A change in the panel shows as drift and is put back.
			{
				PreConfig: func() {
					f.withLock(func() {
						f.limits = mergeLimits(map[string]any{"rules": []any{map[string]any{"id": "default", "limits": map[string]any{"max_guilds": float64(7)}}}})
					})
				},
				Config: config(v1),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(res, plancheck.ResourceActionUpdate)},
				},
				Check: checkFake(func() error {
					if f.limitRule("trusted") == nil {
						return fmt.Errorf("custom rule not restored")
					}
					return nil
				}),
			},
			// Overriding the built-in very_large_guild keeps its feature filter.
			{
				Config: config(`
  rules = {
    very_large_guild = {
      limits = { max_guild_members = 20000000 }
    }
  }
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "rules.%", "1"),
					resource.TestCheckNoResourceAttr(res, "rules.very_large_guild.guild_features"),
					checkFake(func() error {
						if got := fmt.Sprint(f.limitRule("very_large_guild")["filters"]); got != "map[guildFeatures:[VERY_LARGE_GUILD]]" {
							return fmt.Errorf("very_large_guild filters = %s", got)
						}
						if f.limitRule("trusted") != nil {
							return fmt.Errorf("unlisted custom rule not deleted")
						}
						return nil
					}),
				),
			},
			{
				ResourceName:      res,
				ImportState:       true,
				ImportStateId:     "limit-config",
				ImportStateVerify: true,
			},
		},
	})
}
