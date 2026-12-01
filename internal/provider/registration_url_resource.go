package provider

import (
	"context"
	"net/http"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &registrationURLResource{}
	_ resource.ResourceWithConfigure   = &registrationURLResource{}
	_ resource.ResourceWithImportState = &registrationURLResource{}
)

func NewRegistrationURLResource() resource.Resource { return &registrationURLResource{} }

type registrationURLResource struct {
	raw *rawClient
}

type registrationURLModel struct {
	ID               types.String `tfsdk:"id"`
	Label            types.String `tfsdk:"label"`
	ExpiresAt        types.String `tfsdk:"expires_at"`
	MaxUses          types.Int64  `tfsdk:"max_uses"`
	ApprovalRequired types.Bool   `tfsdk:"approval_required"`
	InviteCode       types.String `tfsdk:"invite_code"`
	URL              types.String `tfsdk:"url"`
	Code             types.String `tfsdk:"code"`
	CreatedAt        types.String `tfsdk:"created_at"`
	UseCount         types.Int64  `tfsdk:"use_count"`
}

// registrationURL is a link as the instance configuration lists it.
type registrationURL struct {
	ID               string  `json:"id"`
	Label            *string `json:"label"`
	CreatedAt        string  `json:"created_at"`
	ExpiresAt        *string `json:"expires_at"`
	MaxUses          *int64  `json:"max_uses"`
	UseCount         int64   `json:"use_count"`
	RevokedAt        *string `json:"revoked_at"`
	ApprovalRequired bool    `json:"approval_required"`
	InviteCode       *string `json:"invite_code"`
}

func (r *registrationURLResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_registration_url"
}

func (r *registrationURLResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A registration link made by an admin, which lets people sign up while registration is closed (`fluxer_instance_registration`'s `admin_registration_urls_enabled` must be on). " +
			"Fluxer shows the link once, when it is made, so the provider keeps it in state as the sensitive `url` attribute. " +
			"Fluxer can only relabel a link: changing anything else replaces it with a new link. Destroying the resource revokes the link and removes it from Fluxer's list. " +
			"A link revoked in the admin panel is made again on the next apply.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Link ID.",
				Computed:            true,
				PlanModifiers:       keep,
			},
			"label": schema.StringAttribute{
				MarkdownDescription: "Label shown in the admin panel. Changes in place.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 120)},
			},
			"expires_at": schema.StringAttribute{
				MarkdownDescription: "When the link stops working (RFC 3339, UTC, for example `2027-01-01T00:00:00Z`). Leave unset for a link that doesn't expire.",
				Optional:            true,
				PlanModifiers:       replace,
			},
			"max_uses": schema.Int64Attribute{
				MarkdownDescription: "How many accounts the link can create. Leave unset for no limit.",
				Optional:            true,
				Validators:          []validator.Int64{int64validator.Between(1, 1000000)},
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"approval_required": schema.BoolAttribute{
				MarkdownDescription: "Whether accounts made through the link wait for an admin's approval. Defaults to `false`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"invite_code": schema.StringAttribute{
				MarkdownDescription: "Code of an invite that people who sign up through the link accept once their account exists.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 64)},
				PlanModifiers:       replace,
			},
			"url": schema.StringAttribute{
				MarkdownDescription: "The link to send. Only known for links this resource made: null after an import.",
				Computed:            true,
				Sensitive:           true,
				PlanModifiers:       keep,
			},
			"code": schema.StringAttribute{
				MarkdownDescription: "The code in the link. Only known for links this resource made.",
				Computed:            true,
				Sensitive:           true,
				PlanModifiers:       keep,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the link was made (RFC 3339).",
				Computed:            true,
				PlanModifiers:       keep,
			},
			"use_count": schema.Int64Attribute{
				MarkdownDescription: "How many accounts the link has created so far.",
				Computed:            true,
			},
		},
	}
}

func (r *registrationURLResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.raw = configureRaw(req, resp)
}

func (r *registrationURLResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan registrationURLModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"approval_required": plan.ApprovalRequired.ValueBool()}
	if !plan.Label.IsNull() {
		body["label"] = plan.Label.ValueString()
	}
	if !plan.ExpiresAt.IsNull() {
		body["expires_at"] = plan.ExpiresAt.ValueString()
	}
	if !plan.MaxUses.IsNull() {
		body["max_uses"] = plan.MaxUses.ValueInt64()
	}
	if !plan.InviteCode.IsNull() {
		body["invite_code"] = plan.InviteCode.ValueString()
	}
	var created struct {
		RegistrationURL registrationURL `json:"registration_url"`
		Code            string          `json:"code"`
		URL             string          `json:"url"`
	}
	resp.Diagnostics.Append(r.raw.call(ctx, http.MethodPost, "/admin/instance/registration-urls", body, &created, "create registration URL")...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.URL = types.StringValue(created.URL)
	plan.Code = types.StringValue(created.Code)
	plan.fromAPI(created.RegistrationURL)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *registrationURLResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state registrationURLModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	u, diags := r.find(ctx, state.ID.ValueString())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if u == nil || u.RevokedAt != nil {
		resp.State.RemoveResource(ctx) // revoked or removed outside OpenTofu: plan makes a new link
		return
	}
	state.fromAPI(*u)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *registrationURLResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan registrationURLModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Only the label can change in place; null clears it.
	body := map[string]any{"label": plan.Label.ValueStringPointer()}
	resp.Diagnostics.Append(r.raw.call(ctx, http.MethodPatch, "/admin/instance/registration-urls/"+url.PathEscape(plan.ID.ValueString()), body, nil, "relabel registration URL")...)
	if resp.Diagnostics.HasError() {
		return
	}
	u, diags := r.find(ctx, plan.ID.ValueString())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if u == nil {
		resp.Diagnostics.AddError("Registration URL not found", "Fluxer doesn't list link "+plan.ID.ValueString()+" right after relabelling it.")
		return
	}
	plan.fromAPI(*u)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *registrationURLResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state registrationURLModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The first DELETE revokes the link, a second removes it from the list.
	p := "/admin/instance/registration-urls/" + url.PathEscape(state.ID.ValueString())
	for range 2 {
		status, b, err := r.raw.do(ctx, http.MethodDelete, p, nil)
		if err != nil {
			resp.Diagnostics.AddError("Unable to revoke registration URL", err.Error())
			return
		}
		if status == http.StatusNotFound {
			return
		}
		if status != http.StatusOK && status != http.StatusNoContent {
			resp.Diagnostics.AddError("Unable to revoke registration URL", apiError("revoke registration URL", status, b))
			return
		}
	}
}

func (r *registrationURLResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// find returns the link from the instance configuration's registration.urls, or nil.
func (r *registrationURLResource) find(ctx context.Context, id string) (*registrationURL, diag.Diagnostics) {
	var cfg struct {
		Registration struct {
			URLs []registrationURL `json:"urls"`
		} `json:"registration"`
	}
	diags := r.raw.call(ctx, http.MethodGet, instanceConfigPath, nil, &cfg, "read registration URLs")
	if diags.HasError() {
		return nil, diags
	}
	for i := range cfg.Registration.URLs {
		if cfg.Registration.URLs[i].ID == id {
			return &cfg.Registration.URLs[i], diags
		}
	}
	return nil, diags
}

func (m *registrationURLModel) fromAPI(u registrationURL) {
	m.ID = types.StringValue(u.ID)
	m.Label = types.StringPointerValue(u.Label)
	if m.Label.ValueString() == "" {
		m.Label = types.StringNull()
	}
	// Fluxer respells times (milliseconds): keep the configured spelling of the same instant.
	if u.ExpiresAt == nil || m.ExpiresAt.IsNull() || m.ExpiresAt.IsUnknown() || !sameInstant(m.ExpiresAt.ValueString(), *u.ExpiresAt) {
		m.ExpiresAt = types.StringPointerValue(u.ExpiresAt)
	}
	m.MaxUses = types.Int64PointerValue(u.MaxUses)
	m.ApprovalRequired = types.BoolValue(u.ApprovalRequired)
	m.InviteCode = types.StringPointerValue(u.InviteCode)
	m.CreatedAt = types.StringValue(u.CreatedAt)
	m.UseCount = types.Int64Value(u.UseCount)
}
