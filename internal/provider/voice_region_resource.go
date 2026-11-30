package provider

import (
	"context"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/North-Lab/terraform-provider-fluxer/internal/client"
)

var (
	_ resource.Resource                = &voiceRegionResource{}
	_ resource.ResourceWithConfigure   = &voiceRegionResource{}
	_ resource.ResourceWithImportState = &voiceRegionResource{}
)

func NewVoiceRegionResource() resource.Resource { return &voiceRegionResource{} }

type voiceRegionResource struct {
	client *client.ClientWithResponses
}

type voiceRegionModel struct {
	ID                    types.String  `tfsdk:"id"`
	Name                  types.String  `tfsdk:"name"`
	Emoji                 types.String  `tfsdk:"emoji"`
	Latitude              types.Float64 `tfsdk:"latitude"`
	Longitude             types.Float64 `tfsdk:"longitude"`
	IsDefault             types.Bool    `tfsdk:"is_default"`
	Hidden                types.Bool    `tfsdk:"hidden"`
	VIPOnly               types.Bool    `tfsdk:"vip_only"`
	RequiredGuildFeatures types.Set     `tfsdk:"required_guild_features"`
	AllowedGuildIDs       types.Set     `tfsdk:"allowed_guild_ids"`
	AllowedUserIDs        types.Set     `tfsdk:"allowed_user_ids"`
}

func (r *voiceRegionResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_voice_region"
}

func (r *voiceRegionResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	emptySet := setdefault.StaticValue(stringSet(nil))
	resp.Schema = schema.Schema{
		MarkdownDescription: "A voice region: a named group of voice servers that calls are placed in. Changes made in the admin panel show up as drift and are reverted on the next apply.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Region ID, for example `us-east`. Changing it replaces the region.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Display name in the region picker.",
				Required:            true,
			},
			"emoji": schema.StringAttribute{
				MarkdownDescription: "Emoji shown with the region, usually a flag.",
				Required:            true,
			},
			"latitude": schema.Float64Attribute{
				MarkdownDescription: "Latitude used to place callers in the nearest region.",
				Required:            true,
			},
			"longitude": schema.Float64Attribute{
				MarkdownDescription: "Longitude used to place callers in the nearest region.",
				Required:            true,
			},
			"is_default": schema.BoolAttribute{
				MarkdownDescription: "Whether this is the default region. Defaults to `false`.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(false),
			},
			"hidden": schema.BoolAttribute{
				MarkdownDescription: "Leave the region out of the region picker while placement still uses it. Defaults to `false`.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(false),
			},
			"vip_only": schema.BoolAttribute{
				MarkdownDescription: "Restrict the region to VIP users. Defaults to `false`.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(false),
			},
			"required_guild_features": schema.SetAttribute{
				MarkdownDescription: "Guild features a guild needs to use this region.",
				ElementType:         types.StringType,
				Optional:            true, Computed: true, Default: emptySet,
			},
			"allowed_guild_ids": schema.SetAttribute{
				MarkdownDescription: "Guild IDs explicitly allowed to use this region.",
				ElementType:         types.StringType,
				Optional:            true, Computed: true, Default: emptySet,
			},
			"allowed_user_ids": schema.SetAttribute{
				MarkdownDescription: "User IDs explicitly allowed to use this region.",
				ElementType:         types.StringType,
				Optional:            true, Computed: true, Default: emptySet,
			},
		},
	}
}

func (r *voiceRegionResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureResource(req, resp)
}

func (r *voiceRegionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan voiceRegionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	features := setStrings(ctx, plan.RequiredGuildFeatures, &resp.Diagnostics)
	guilds := snowflakes(setStrings(ctx, plan.AllowedGuildIDs, &resp.Diagnostics), &resp.Diagnostics)
	users := snowflakes(setStrings(ctx, plan.AllowedUserIDs, &resp.Diagnostics), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	body := client.CreateVoiceRegionRequest{
		Id:                    plan.ID.ValueString(),
		Name:                  plan.Name.ValueString(),
		Emoji:                 plan.Emoji.ValueString(),
		Latitude:              plan.Latitude.ValueFloat64(),
		Longitude:             plan.Longitude.ValueFloat64(),
		IsDefault:             plan.IsDefault.ValueBoolPointer(),
		Hidden:                plan.Hidden.ValueBoolPointer(),
		VipOnly:               plan.VIPOnly.ValueBoolPointer(),
		RequiredGuildFeatures: &features,
		AllowedGuildIds:       &guilds,
		AllowedUserIds:        &users,
	}
	res, err := r.client.CreateAdminVoiceRegionWithResponse(ctx, body)
	if err != nil {
		resp.Diagnostics.AddError("Unable to create voice region", err.Error())
		return
	}
	if res.StatusCode() != http.StatusOK && res.StatusCode() != http.StatusCreated {
		resp.Diagnostics.AddError("Unable to create voice region", apiError("create region", res.StatusCode(), res.Body))
		return
	}
	resp.Diagnostics.Append(r.read(ctx, plan.ID.ValueString(), &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *voiceRegionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state voiceRegionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found, diags := r.readFound(ctx, state.ID.ValueString(), &state)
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

func (r *voiceRegionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan voiceRegionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	features := setStrings(ctx, plan.RequiredGuildFeatures, &resp.Diagnostics)
	guilds := snowflakes(setStrings(ctx, plan.AllowedGuildIDs, &resp.Diagnostics), &resp.Diagnostics)
	users := snowflakes(setStrings(ctx, plan.AllowedUserIDs, &resp.Diagnostics), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	// Every field, so the region matches the plan whatever was changed in the panel.
	body := client.UpdateVoiceRegionRequestBody{
		Name:                  plan.Name.ValueStringPointer(),
		Emoji:                 plan.Emoji.ValueStringPointer(),
		Latitude:              plan.Latitude.ValueFloat64Pointer(),
		Longitude:             plan.Longitude.ValueFloat64Pointer(),
		IsDefault:             plan.IsDefault.ValueBoolPointer(),
		Hidden:                plan.Hidden.ValueBoolPointer(),
		VipOnly:               plan.VIPOnly.ValueBoolPointer(),
		RequiredGuildFeatures: &features,
		AllowedGuildIds:       &guilds,
		AllowedUserIds:        &users,
	}
	res, err := r.client.UpdateAdminVoiceRegionWithResponse(ctx, plan.ID.ValueString(), body)
	if err != nil {
		resp.Diagnostics.AddError("Unable to update voice region", err.Error())
		return
	}
	if res.StatusCode() != http.StatusOK {
		resp.Diagnostics.AddError("Unable to update voice region", apiError("update region", res.StatusCode(), res.Body))
		return
	}
	resp.Diagnostics.Append(r.read(ctx, plan.ID.ValueString(), &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *voiceRegionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state voiceRegionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	res, err := r.client.DeleteAdminVoiceRegionWithResponse(ctx, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to delete voice region", err.Error())
		return
	}
	if res.StatusCode() != http.StatusOK && res.StatusCode() != http.StatusNoContent && res.StatusCode() != http.StatusNotFound {
		resp.Diagnostics.AddError("Unable to delete voice region", apiError("delete region", res.StatusCode(), res.Body))
	}
}

func (r *voiceRegionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// read refreshes m from the API and fails if the region is gone.
func (r *voiceRegionResource) read(ctx context.Context, id string, m *voiceRegionModel) diag.Diagnostics {
	found, diags := r.readFound(ctx, id, m)
	if !diags.HasError() && !found {
		diags.AddError("Voice region not found", "The API doesn't return region "+id+" right after writing it.")
	}
	return diags
}

// readFound refreshes m from the API. The API answers a missing region with 200 and
// {"region": null}; a 404 counts as missing too.
func (r *voiceRegionResource) readFound(ctx context.Context, id string, m *voiceRegionModel) (bool, diag.Diagnostics) {
	var diags diag.Diagnostics
	res, err := r.client.GetAdminVoiceRegionWithResponse(ctx, id, nil)
	if err != nil {
		diags.AddError("Unable to read voice region", err.Error())
		return false, diags
	}
	if res.StatusCode() == http.StatusNotFound {
		return false, diags
	}
	if res.StatusCode() != http.StatusOK || res.JSON200 == nil {
		diags.AddError("Unable to read voice region", apiError("read region", res.StatusCode(), res.Body))
		return false, diags
	}
	if !res.JSON200.Region.IsSpecified() || res.JSON200.Region.IsNull() {
		return false, diags
	}
	g := res.JSON200.Region.MustGet()
	m.ID = types.StringValue(g.Id)
	m.Name = types.StringValue(g.Name)
	m.Emoji = types.StringValue(g.Emoji)
	m.Latitude = types.Float64Value(g.Latitude)
	m.Longitude = types.Float64Value(g.Longitude)
	m.IsDefault = types.BoolValue(g.IsDefault)
	m.Hidden = types.BoolValue(g.Hidden)
	m.VIPOnly = types.BoolValue(g.VipOnly)
	m.RequiredGuildFeatures = stringSet(g.RequiredGuildFeatures)
	m.AllowedGuildIDs = stringSet(g.AllowedGuildIds)
	m.AllowedUserIDs = stringSet(g.AllowedUserIds)
	return true, diags
}
