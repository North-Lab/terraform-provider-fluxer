package provider

import (
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

var testProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"fluxer": providerserver.NewProtocol6WithError(New("test")()),
}

func testConfig(endpoint, secret, version, extra string) string {
	return fmt.Sprintf(`
provider "fluxer" {
  endpoint      = %[1]q
  admin_api_key = "test-admin-key"
}

resource "fluxer_voice_region" "us_east" {
  id         = "us-east"
  name       = "US East"
  emoji      = "🇺🇸"
  latitude   = 38.9072
  longitude  = -77.0369
  is_default = true
}

resource "fluxer_voice_server" "vps" {
  region_id             = fluxer_voice_region.us_east.id
  server_id             = "vps-1"
  endpoint              = "wss://voice.example.com"
  api_key               = "fluxer-voice-1"
  api_secret_wo         = %[2]q
  api_secret_wo_version = %[3]q
  public_ipv4           = "203.0.113.7"
  %[4]s
}
`, endpoint, secret, version, extra)
}

// noSecretInState fails if the write-only secret reached the state.
func noSecretInState(secret string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		for _, rs := range s.RootModule().Resources {
			for k, v := range rs.Primary.Attributes {
				if v == secret {
					return fmt.Errorf("secret found in state at %s.%s", rs.Type, k)
				}
			}
		}
		return nil
	}
}

func TestVoiceRegionAndServer(t *testing.T) {
	f, srv := newFakeFluxer(t)
	const key = "us-east/vps-1"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			// Create both; the framework fails the step if a re-plan isn't empty.
			{
				Config: testConfig(srv.URL, "secret-one", "1", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fluxer_voice_server.vps", "id", key),
					resource.TestCheckResourceAttr("fluxer_voice_server.vps", "is_active", "true"),
					resource.TestCheckResourceAttr("fluxer_voice_server.vps", "draining", "false"),
					resource.TestCheckNoResourceAttr("fluxer_voice_server.vps", "api_secret_wo"),
					resource.TestCheckResourceAttr("fluxer_voice_region.us_east", "latitude", "38.9072"),
					noSecretInState("secret-one"),
					func(*terraform.State) error {
						if got := f.secret(key); got != "secret-one" {
							return fmt.Errorf("API got secret %q, want secret-one", got)
						}
						return nil
					},
				),
			},
			// Edits in the admin panel are drift: planned as in-place updates, then reverted.
			{
				PreConfig: func() {
					f.set("server", key, "draining", true)
					f.set("server", key, "notes", "edited in the panel")
					f.set("region", "us-east", "name", "Renamed in the panel")
				},
				Config: testConfig(srv.URL, "secret-one", "1", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fluxer_voice_server.vps", plancheck.ResourceActionUpdate),
						plancheck.ExpectResourceAction("fluxer_voice_region.us_east", plancheck.ResourceActionUpdate),
					},
				},
				Check: func(*terraform.State) error {
					if f.get("server", key, "draining") != false || f.get("server", key, "notes") != nil {
						return fmt.Errorf("drift not reverted: draining=%v notes=%v", f.get("server", key, "draining"), f.get("server", key, "notes"))
					}
					if f.get("region", "us-east", "name") != "US East" {
						return fmt.Errorf("region name not reverted: %v", f.get("region", "us-east", "name"))
					}
					return nil
				},
			},
			// A new secret goes out only with a new version.
			{
				Config: testConfig(srv.URL, "secret-two", "2", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fluxer_voice_server.vps", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					noSecretInState("secret-two"),
					func(*terraform.State) error {
						if got := f.secret(key); got != "secret-two" {
							return fmt.Errorf("API got secret %q, want secret-two", got)
						}
						return nil
					},
				),
			},
			// Optional fields set and cleared; clearing sends null.
			{
				Config: testConfig(srv.URL, "secret-two", "2", `notes = "managed by tofu"
  soft_connection_limit = 50`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("fluxer_voice_server.vps", "notes", "managed by tofu"),
					resource.TestCheckResourceAttr("fluxer_voice_server.vps", "soft_connection_limit", "50"),
				),
			},
			{
				Config: testConfig(srv.URL, "secret-two", "2", ""),
				Check: func(*terraform.State) error {
					if f.get("server", key, "notes") != nil || f.get("server", key, "soft_connection_limit") != nil {
						return fmt.Errorf("optional fields not cleared")
					}
					return nil
				},
			},
			// Deleted in the panel: planned as a create.
			{
				PreConfig: func() { f.remove("server", key) },
				Config:    testConfig(srv.URL, "secret-two", "2", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("fluxer_voice_server.vps", plancheck.ResourceActionCreate),
					},
				},
			},
			// Import by <region_id>/<server_id>; the secret can't be imported.
			{
				ResourceName:            "fluxer_voice_server.vps",
				ImportState:             true,
				ImportStateId:           key,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"api_key", "api_secret_wo", "api_secret_wo_version"},
			},
			{
				ResourceName:      "fluxer_voice_region.us_east",
				ImportState:       true,
				ImportStateId:     "us-east",
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccLive runs against a real Fluxer with FLUXER_ENDPOINT and FLUXER_ADMIN_API_KEY,
// creating and destroying a hidden, inactive region and server named tfacc-*.
func TestAccLive(t *testing.T) {
	if os.Getenv("FLUXER_ENDPOINT") == "" || os.Getenv("FLUXER_ADMIN_API_KEY") == "" {
		t.Skip("FLUXER_ENDPOINT and FLUXER_ADMIN_API_KEY not set")
	}
	cfg := func(notes string) string {
		return fmt.Sprintf(`
resource "fluxer_voice_region" "acc" {
  id        = "tfacc"
  name      = "Provider acceptance test"
  emoji     = "🧪"
  latitude  = 38.9072
  longitude = -77.0369
  hidden    = true
}

resource "fluxer_voice_server" "acc" {
  region_id             = fluxer_voice_region.acc.id
  server_id             = "tfacc-1"
  endpoint              = "wss://voice.invalid"
  api_key               = "tfacc-key"
  api_secret_wo         = "tfacc-not-a-real-secret"
  api_secret_wo_version = "1"
  is_active             = false
  draining              = true
  notes                 = %q
}
`, notes)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg("created")},
			{Config: cfg("updated"), Check: resource.TestCheckResourceAttr("fluxer_voice_server.acc", "notes", "updated")},
			{ResourceName: "fluxer_voice_server.acc", ImportState: true, ImportStateId: "tfacc/tfacc-1", ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{"api_key", "api_secret_wo", "api_secret_wo_version"}},
		},
	})
}
