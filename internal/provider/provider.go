// Package provider implements the Fluxer provider: instance configuration, access (admin
// API keys, registration links, user ACLs), blocklists and voice, through Fluxer's admin
// API, authenticated with an admin API key.
package provider

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/North-Lab/terraform-provider-fluxer/internal/client"
)

var _ provider.Provider = &FluxerProvider{}

// FluxerProvider defines the provider implementation.
type FluxerProvider struct {
	// version is "dev" for local builds, the release version otherwise, and "test" in tests.
	version string
}

// FluxerProviderModel describes the provider configuration.
type FluxerProviderModel struct {
	Endpoint    types.String `tfsdk:"endpoint"`
	AdminAPIKey types.String `tfsdk:"admin_api_key"`
}

func (p *FluxerProvider) Metadata(ctx context.Context, req provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "fluxer"
	resp.Version = p.version
}

func (p *FluxerProvider) Schema(ctx context.Context, req provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a Fluxer instance through its admin API: instance configuration and limits, admin API keys, registration links and user permissions, blocklists, and voice regions and servers.",
		Attributes: map[string]schema.Attribute{
			"endpoint": schema.StringAttribute{
				MarkdownDescription: "Base URL of the Fluxer API, for example `https://chat.example.com/api`. Can also be set with `FLUXER_ENDPOINT`.",
				Optional:            true,
			},
			"admin_api_key": schema.StringAttribute{
				MarkdownDescription: "Admin API key (admin panel > API keys) with the permissions the configuration needs: for example `voice:region:*` and `voice:server:*` for voice, `instance:config:view` and `instance:config:update` for instance configuration and registration links, `instance:limit_config:*` for limits, `admin_api_key:manage`, `acl:set:user` and the `ban:*` permissions of each blocklist. Can also be set with `FLUXER_ADMIN_API_KEY`.",
				Optional:            true,
				Sensitive:           true,
			},
		},
	}
}

// providerData is handed to every resource.
type providerData struct {
	client *client.ClientWithResponses
	raw    *rawClient
}

func (p *FluxerProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var data FluxerProviderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	endpoint := os.Getenv("FLUXER_ENDPOINT")
	if !data.Endpoint.IsNull() && !data.Endpoint.IsUnknown() {
		endpoint = data.Endpoint.ValueString()
	}
	key := os.Getenv("FLUXER_ADMIN_API_KEY")
	if !data.AdminAPIKey.IsNull() && !data.AdminAPIKey.IsUnknown() {
		key = data.AdminAPIKey.ValueString()
	}
	if endpoint == "" {
		resp.Diagnostics.AddAttributeError(path.Root("endpoint"), "Missing Fluxer API endpoint",
			"Set endpoint in the provider configuration or FLUXER_ENDPOINT, for example https://chat.example.com/api.")
	}
	if key == "" {
		resp.Diagnostics.AddAttributeError(path.Root("admin_api_key"), "Missing Fluxer admin API key",
			"Set admin_api_key in the provider configuration or FLUXER_ADMIN_API_KEY.")
	}
	if resp.Diagnostics.HasError() {
		return
	}

	userAgent := "terraform-provider-fluxer/" + p.version
	server := strings.TrimRight(endpoint, "/")
	httpClient := &http.Client{Timeout: 30 * time.Second}
	auth := func(ctx context.Context, r *http.Request) error {
		r.Header.Set("Authorization", "Admin "+key)
		r.Header.Set("User-Agent", userAgent)
		return nil
	}
	c, err := client.NewClientWithResponses(server, client.WithHTTPClient(httpClient), client.WithRequestEditorFn(auth))
	if err != nil {
		resp.Diagnostics.AddError("Unable to create Fluxer API client", err.Error())
		return
	}
	pd := &providerData{
		client: c,
		raw:    &rawClient{server: server, doer: httpClient, editors: []client.RequestEditorFn{auth}},
	}
	resp.ResourceData = pd
	resp.DataSourceData = pd
}

func (p *FluxerProvider) Resources(ctx context.Context) []func() resource.Resource {
	resources := []func() resource.Resource{
		NewVoiceRegionResource,
		NewVoiceServerResource,
		NewAdminAPIKeyResource,
		NewRegistrationURLResource,
		NewUserACLsResource,
		NewBlocklistEntryResource,
		NewLimitConfigResource,
	}
	for _, def := range instanceSections {
		resources = append(resources, func() resource.Resource { return newInstanceSectionResource(def) })
	}
	return resources
}

func (p *FluxerProvider) DataSources(ctx context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{NewACLsDataSource, NewUserDataSource}
}

// New returns a constructor for the provider at the given version.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &FluxerProvider{version: version}
	}
}
