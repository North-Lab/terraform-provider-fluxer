package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/oapi-codegen/nullable"

	"github.com/North-Lab/terraform-provider-fluxer/internal/client"
)

var (
	_ resource.Resource                = &voiceServerResource{}
	_ resource.ResourceWithConfigure   = &voiceServerResource{}
	_ resource.ResourceWithImportState = &voiceServerResource{}
)

func NewVoiceServerResource() resource.Resource { return &voiceServerResource{} }

type voiceServerResource struct {
	client *client.ClientWithResponses
}

type voiceServerModel struct {
	ID                    types.String  `tfsdk:"id"`
	RegionID              types.String  `tfsdk:"region_id"`
	ServerID              types.String  `tfsdk:"server_id"`
	Endpoint              types.String  `tfsdk:"endpoint"`
	APIKey                types.String  `tfsdk:"api_key"`
	APISecretWO           types.String  `tfsdk:"api_secret_wo"`
	APISecretWOVersion    types.String  `tfsdk:"api_secret_wo_version"`
	Latitude              types.Float64 `tfsdk:"latitude"`
	Longitude             types.Float64 `tfsdk:"longitude"`
	IsActive              types.Bool    `tfsdk:"is_active"`
	Draining              types.Bool    `tfsdk:"draining"`
	SoftConnectionLimit   types.Int64   `tfsdk:"soft_connection_limit"`
	Notes                 types.String  `tfsdk:"notes"`
	InternalEndpoint      types.String  `tfsdk:"internal_endpoint"`
	PublicIPv4            types.String  `tfsdk:"public_ipv4"`
	PublicIPv6            types.String  `tfsdk:"public_ipv6"`
	VIPOnly               types.Bool    `tfsdk:"vip_only"`
	RequiredGuildFeatures types.Set     `tfsdk:"required_guild_features"`
	AllowedGuildIDs       types.Set     `tfsdk:"allowed_guild_ids"`
	AllowedUserIDs        types.Set     `tfsdk:"allowed_user_ids"`
}

func (r *voiceServerResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_voice_server"
}

func (r *voiceServerResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	emptySet := setdefault.StaticValue(stringSet(nil))
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A LiveKit server in a voice region. The API secret is write-only: it is sent to Fluxer but never stored in state or shown in plans, and the API never returns it, so change `api_secret_wo_version` to send a new one. Changes made in the admin panel to anything else show up as drift and are reverted on the next apply.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "`<region_id>/<server_id>`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"region_id": schema.StringAttribute{
				MarkdownDescription: "Region the server belongs to. Changing it replaces the server.",
				Required:            true, PlanModifiers: replace,
			},
			"server_id": schema.StringAttribute{
				MarkdownDescription: "Server ID, unique within the region. Changing it replaces the server.",
				Required:            true, PlanModifiers: replace,
			},
			"endpoint": schema.StringAttribute{
				MarkdownDescription: "Signalling WebSocket URL clients connect to, for example `wss://voice.example.com`.",
				Required:            true,
			},
			"api_key": schema.StringAttribute{
				MarkdownDescription: "LiveKit API key name. Each server needs its own. The API doesn't return it, so a change made in the panel isn't detected.",
				Required:            true,
			},
			"api_secret_wo": schema.StringAttribute{
				MarkdownDescription: "LiveKit API secret for `api_key`. Write-only (OpenTofu 1.11+, Terraform 1.11+): never stored in state.",
				Required:            true, Sensitive: true, WriteOnly: true,
			},
			"api_secret_wo_version": schema.StringAttribute{
				MarkdownDescription: "Any value that changes when the secret does, for example a hash of it or a counter. A change sends `api_secret_wo` again.",
				Optional:            true,
			},
			"latitude": schema.Float64Attribute{
				MarkdownDescription: "Latitude override for this server; the region's otherwise. Set with `longitude`.",
				Optional:            true,
			},
			"longitude": schema.Float64Attribute{
				MarkdownDescription: "Longitude override for this server; the region's otherwise. Set with `latitude`.",
				Optional:            true,
			},
			"is_active": schema.BoolAttribute{
				MarkdownDescription: "Whether placement may use the server. Defaults to `true`.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(true),
			},
			"draining": schema.BoolAttribute{
				MarkdownDescription: "Send new calls elsewhere while calls on this server finish. Defaults to `false`.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(false),
			},
			"soft_connection_limit": schema.Int64Attribute{
				MarkdownDescription: "Connection count above which placement prefers another server. No limit when unset.",
				Optional:            true,
			},
			"notes": schema.StringAttribute{
				MarkdownDescription: "Free-form notes, shown to admins only.",
				Optional:            true,
			},
			"internal_endpoint": schema.StringAttribute{
				MarkdownDescription: "URL Fluxer uses for LiveKit's control API and health checks. `endpoint` when unset.",
				Optional:            true,
			},
			"public_ipv4": schema.StringAttribute{
				MarkdownDescription: "Public IPv4 address LiveKit gives to clients, shown in the panel and used by `rexctl voice test`.",
				Optional:            true,
			},
			"public_ipv6": schema.StringAttribute{
				MarkdownDescription: "Public IPv6 address LiveKit gives to clients.",
				Optional:            true,
			},
			"vip_only": schema.BoolAttribute{
				MarkdownDescription: "Restrict the server to VIP users. Defaults to `false`.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(false),
			},
			"required_guild_features": schema.SetAttribute{
				MarkdownDescription: "Guild features a guild needs to use this server.",
				ElementType:         types.StringType,
				Optional:            true, Computed: true, Default: emptySet,
			},
			"allowed_guild_ids": schema.SetAttribute{
				MarkdownDescription: "Guild IDs explicitly allowed to use this server.",
				ElementType:         types.StringType,
				Optional:            true, Computed: true, Default: emptySet,
			},
			"allowed_user_ids": schema.SetAttribute{
				MarkdownDescription: "User IDs explicitly allowed to use this server.",
				ElementType:         types.StringType,
				Optional:            true, Computed: true, Default: emptySet,
			},
		},
	}
}

func (r *voiceServerResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureResource(req, resp)
}

// nullableString is null in the API when the attribute is unset, so a PATCH clears a
// value someone set in the panel.
func nullableString(v types.String) nullable.Nullable[string] {
	if v.IsNull() || v.IsUnknown() {
		return nullable.NewNullNullable[string]()
	}
	return nullable.NewNullableWithValue(v.ValueString())
}

func nullableFloat(v types.Float64) nullable.Nullable[float64] {
	if v.IsNull() || v.IsUnknown() {
		return nullable.NewNullNullable[float64]()
	}
	return nullable.NewNullableWithValue(v.ValueFloat64())
}

func nullableInt(v types.Int64) nullable.Nullable[int] {
	if v.IsNull() || v.IsUnknown() {
		return nullable.NewNullNullable[int]()
	}
	return nullable.NewNullableWithValue(int(v.ValueInt64()))
}

// lists reads the three set attributes.
func (m *voiceServerModel) lists(ctx context.Context, diags *diag.Diagnostics) (features []string, guilds, users []client.SnowflakeType) {
	features = setStrings(ctx, m.RequiredGuildFeatures, diags)
	guilds = snowflakes(setStrings(ctx, m.AllowedGuildIDs, diags), diags)
	users = snowflakes(setStrings(ctx, m.AllowedUserIDs, diags), diags)
	return
}

func (r *voiceServerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config voiceServerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...) // write-only values are only in the config
	if resp.Diagnostics.HasError() {
		return
	}
	features, guilds, users := plan.lists(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	body := client.CreateVoiceServerRequestBody{
		ServerId:              plan.ServerID.ValueString(),
		Endpoint:              plan.Endpoint.ValueString(),
		ApiKey:                plan.APIKey.ValueString(),
		ApiSecret:             config.APISecretWO.ValueString(),
		Latitude:              nullableFloat(plan.Latitude),
		Longitude:             nullableFloat(plan.Longitude),
		IsActive:              plan.IsActive.ValueBoolPointer(),
		Draining:              plan.Draining.ValueBoolPointer(),
		SoftConnectionLimit:   nullableInt(plan.SoftConnectionLimit),
		Notes:                 nullableString(plan.Notes),
		InternalEndpoint:      nullableString(plan.InternalEndpoint),
		PublicIpv4:            nullableString(plan.PublicIPv4),
		PublicIpv6:            nullableString(plan.PublicIPv6),
		VipOnly:               plan.VIPOnly.ValueBoolPointer(),
		RequiredGuildFeatures: &features,
		AllowedGuildIds:       &guilds,
		AllowedUserIds:        &users,
	}
	res, err := r.client.CreateAdminVoiceServerWithResponse(ctx, plan.RegionID.ValueString(), body)
	if err != nil {
		resp.Diagnostics.AddError("Unable to create voice server", err.Error())
		return
	}
	if res.StatusCode() != http.StatusOK && res.StatusCode() != http.StatusCreated {
		resp.Diagnostics.AddError("Unable to create voice server", apiError("create server", res.StatusCode(), res.Body))
		return
	}
	resp.Diagnostics.Append(r.read(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *voiceServerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state voiceServerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found, diags := r.readFound(ctx, &state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !found {
		resp.State.RemoveResource(ctx) // deleted outside OpenTofu: plan creates it again
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *voiceServerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, config voiceServerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	features, guilds, users := plan.lists(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	// Every field, the secret included, so the server matches the plan whatever was
	// changed in the panel.
	secret := config.APISecretWO.ValueString()
	body := client.UpdateVoiceServerRequestBody{
		Endpoint:              plan.Endpoint.ValueStringPointer(),
		ApiKey:                plan.APIKey.ValueStringPointer(),
		ApiSecret:             &secret,
		Latitude:              nullableFloat(plan.Latitude),
		Longitude:             nullableFloat(plan.Longitude),
		IsActive:              plan.IsActive.ValueBoolPointer(),
		Draining:              plan.Draining.ValueBoolPointer(),
		SoftConnectionLimit:   nullableInt(plan.SoftConnectionLimit),
		Notes:                 nullableString(plan.Notes),
		InternalEndpoint:      nullableString(plan.InternalEndpoint),
		PublicIpv4:            nullableString(plan.PublicIPv4),
		PublicIpv6:            nullableString(plan.PublicIPv6),
		VipOnly:               plan.VIPOnly.ValueBoolPointer(),
		RequiredGuildFeatures: &features,
		AllowedGuildIds:       &guilds,
		AllowedUserIds:        &users,
	}
	res, err := r.client.UpdateAdminVoiceServerWithResponse(ctx, plan.RegionID.ValueString(), plan.ServerID.ValueString(), body)
	if err != nil {
		resp.Diagnostics.AddError("Unable to update voice server", err.Error())
		return
	}
	if res.StatusCode() != http.StatusOK {
		resp.Diagnostics.AddError("Unable to update voice server", apiError("update server", res.StatusCode(), res.Body))
		return
	}
	resp.Diagnostics.Append(r.read(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *voiceServerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state voiceServerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	res, err := r.client.DeleteAdminVoiceServerWithResponse(ctx, state.RegionID.ValueString(), state.ServerID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to delete voice server", err.Error())
		return
	}
	if res.StatusCode() != http.StatusOK && res.StatusCode() != http.StatusNoContent && res.StatusCode() != http.StatusNotFound {
		resp.Diagnostics.AddError("Unable to delete voice server", apiError("delete server", res.StatusCode(), res.Body))
	}
}

// ImportState takes `<region_id>/<server_id>`. The secret can't be imported (the API never
// returns it): the next change, or a new api_secret_wo_version, sends the configured one.
func (r *voiceServerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	region, server, ok := strings.Cut(req.ID, "/")
	if !ok || region == "" || server == "" {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("expected <region_id>/<server_id>, got %q", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("region_id"), region)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("server_id"), server)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

func (r *voiceServerResource) read(ctx context.Context, m *voiceServerModel) diag.Diagnostics {
	found, diags := r.readFound(ctx, m)
	if !diags.HasError() && !found {
		diags.AddError("Voice server not found", "The API doesn't return server "+m.ServerID.ValueString()+" right after writing it.")
	}
	return diags
}

// readFound refreshes m from the API. Missing servers come back as 200 with
// {"server": null}; a 404 counts as missing too. The secret and api_secret_wo_version are
// left as they are: the API never returns the secret.
func (r *voiceServerResource) readFound(ctx context.Context, m *voiceServerModel) (bool, diag.Diagnostics) {
	var diags diag.Diagnostics
	region, server := m.RegionID.ValueString(), m.ServerID.ValueString()
	res, err := r.client.GetAdminVoiceServerWithResponse(ctx, region, server)
	if err != nil {
		diags.AddError("Unable to read voice server", err.Error())
		return false, diags
	}
	if res.StatusCode() == http.StatusNotFound {
		return false, diags
	}
	if res.StatusCode() != http.StatusOK || res.JSON200 == nil {
		diags.AddError("Unable to read voice server", apiError("read server", res.StatusCode(), res.Body))
		return false, diags
	}
	if !res.JSON200.Server.IsSpecified() || res.JSON200.Server.IsNull() {
		return false, diags
	}
	s := res.JSON200.Server.MustGet()
	m.ID = types.StringValue(s.RegionId + "/" + s.ServerId)
	m.RegionID = types.StringValue(s.RegionId)
	m.ServerID = types.StringValue(s.ServerId)
	m.Endpoint = types.StringValue(s.Endpoint)
	m.Latitude = floatValue(s.Latitude)
	m.Longitude = floatValue(s.Longitude)
	m.IsActive = types.BoolValue(s.IsActive)
	m.Draining = types.BoolValue(s.Draining)
	m.SoftConnectionLimit = intValue(s.SoftConnectionLimit)
	m.Notes = stringValue(s.Notes)
	m.InternalEndpoint = stringValue(s.InternalEndpoint)
	m.PublicIPv4 = stringValue(s.PublicIpv4)
	m.PublicIPv6 = stringValue(s.PublicIpv6)
	m.VIPOnly = types.BoolValue(s.VipOnly)
	m.RequiredGuildFeatures = stringSet(s.RequiredGuildFeatures)
	m.AllowedGuildIDs = stringSet(s.AllowedGuildIds)
	m.AllowedUserIDs = stringSet(s.AllowedUserIds)
	m.APISecretWO = types.StringNull() // write-only: never in state
	return true, diags
}

func stringValue(n nullable.Nullable[string]) types.String {
	if !n.IsSpecified() || n.IsNull() {
		return types.StringNull()
	}
	return types.StringValue(n.MustGet())
}

func floatValue(n nullable.Nullable[float64]) types.Float64 {
	if !n.IsSpecified() || n.IsNull() {
		return types.Float64Null()
	}
	return types.Float64Value(n.MustGet())
}

func intValue(n nullable.Nullable[int]) types.Int64 {
	if !n.IsSpecified() || n.IsNull() {
		return types.Int64Null()
	}
	return types.Int64Value(int64(n.MustGet()))
}
