package provider

import (
	"context"
	"net/http"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &userACLsResource{}
	_ resource.ResourceWithConfigure   = &userACLsResource{}
	_ resource.ResourceWithImportState = &userACLsResource{}
)

func NewUserACLsResource() resource.Resource { return &userACLsResource{} }

type userACLsResource struct {
	raw *rawClient
}

type userACLsModel struct {
	ID     types.String `tfsdk:"id"`
	UserID types.String `tfsdk:"user_id"`
	ACLs   types.Set    `tfsdk:"acls"`
}

// adminUser is the part of Fluxer's admin view of a user the provider exposes. The rest
// (email, IP addresses, date of birth and so on) stays out of state on purpose.
type adminUser struct {
	ID         string   `json:"id"`
	Username   string   `json:"username"`
	GlobalName *string  `json:"global_name"`
	Bot        bool     `json:"bot"`
	System     bool     `json:"system"`
	ACLs       []string `json:"acls"`
	Traits     []string `json:"traits"`
}

func (r *userACLsResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_user_acls"
}

func (r *userACLsResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The admin permissions of one user account, as a whole: ACLs added in the admin panel show as drift and are removed on the next apply. " +
			"Destroying the resource removes all of the user's admin permissions. Take care managing the account the provider's key belongs to: removing its permissions locks the key out too.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The user ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"user_id": schema.StringAttribute{
				MarkdownDescription: "ID of the user. The `fluxer_user` data source looks users up.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"acls": schema.SetAttribute{
				MarkdownDescription: "Admin permissions, such as `instance:config:view`; `*` grants all. Empty removes admin access.",
				ElementType:         types.StringType,
				Required:            true,
				Validators:          aclValidators(),
			},
		},
	}
}

func (r *userACLsResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.raw = configureRaw(req, resp)
}

func (r *userACLsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Plan.Get, &resp.State, &resp.Diagnostics)
}

func (r *userACLsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Plan.Get, &resp.State, &resp.Diagnostics)
}

func (r *userACLsResource) write(ctx context.Context, get func(context.Context, any) diag.Diagnostics, state interface {
	Set(context.Context, any) diag.Diagnostics
}, diags *diag.Diagnostics) {
	var plan userACLsModel
	diags.Append(get(ctx, &plan)...)
	if diags.HasError() {
		return
	}
	acls := setStrings(ctx, plan.ACLs, diags)
	var out struct {
		User adminUser `json:"user"`
	}
	diags.Append(r.raw.call(ctx, http.MethodPut, userPath(plan.UserID.ValueString())+"/acls", map[string]any{"acls": acls}, &out, "set user ACLs")...)
	if diags.HasError() {
		return
	}
	plan.ID = plan.UserID
	plan.ACLs = stringSet(out.User.ACLs)
	diags.Append(state.Set(ctx, &plan)...)
}

func (r *userACLsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state userACLsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	u, diags := lookupUser(ctx, r.raw, state.UserID.ValueString())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if u == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.ID = types.StringValue(u.ID)
	state.UserID = types.StringValue(u.ID)
	state.ACLs = stringSet(u.ACLs)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *userACLsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state userACLsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	status, b, err := r.raw.do(ctx, http.MethodPut, userPath(state.UserID.ValueString())+"/acls", map[string]any{"acls": []string{}})
	if err != nil {
		resp.Diagnostics.AddError("Unable to remove user ACLs", err.Error())
		return
	}
	if status != http.StatusOK && status != http.StatusNotFound {
		resp.Diagnostics.AddError("Unable to remove user ACLs", apiError("remove user ACLs", status, b))
	}
}

func (r *userACLsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("user_id"), req, resp)
}

func userPath(id string) string { return "/admin/users/" + url.PathEscape(id) }

// lookupUser returns a user by ID ("@me" for the key's own), or nil if there is none.
func lookupUser(ctx context.Context, raw *rawClient, id string) (*adminUser, diag.Diagnostics) {
	if id == "@me" {
		var me struct {
			User adminUser `json:"user"`
		}
		diags := raw.call(ctx, http.MethodGet, userPath("@me"), nil, &me, "read the current admin")
		return &me.User, diags
	}
	var out struct {
		Users []adminUser `json:"users"`
	}
	found, diags := raw.get(ctx, userPath(id), &out, "look up user")
	if !found || diags.HasError() || len(out.Users) == 0 {
		return nil, diags
	}
	return &out.Users[0], diags
}
