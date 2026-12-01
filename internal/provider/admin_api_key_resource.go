package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &adminAPIKeyResource{}
	_ resource.ResourceWithConfigure   = &adminAPIKeyResource{}
	_ resource.ResourceWithImportState = &adminAPIKeyResource{}
)

func NewAdminAPIKeyResource() resource.Resource { return &adminAPIKeyResource{} }

type adminAPIKeyResource struct {
	raw *rawClient
}

type adminAPIKeyModel struct {
	ID              types.String `tfsdk:"id"`
	Name            types.String `tfsdk:"name"`
	ACLs            types.Set    `tfsdk:"acls"`
	ExpiresInDays   types.Int64  `tfsdk:"expires_in_days"`
	ExpiresAt       types.String `tfsdk:"expires_at"`
	CreatedAt       types.String `tfsdk:"created_at"`
	CreatedByUserID types.String `tfsdk:"created_by_user_id"`
	Key             types.String `tfsdk:"key"`
}

// adminAPIKey is the API's view of a key (never with the key itself, except on create).
type adminAPIKey struct {
	KeyID           string   `json:"key_id"`
	Key             string   `json:"key"`
	Name            string   `json:"name"`
	CreatedAt       string   `json:"created_at"`
	ExpiresAt       *string  `json:"expires_at"`
	ACLs            []string `json:"acls"`
	CreatedByUserID string   `json:"created_by_user_id"`
}

// adminACLs are the permission names the embedded OpenAPI document knows (AdminAclType).
var adminACLs = sync.OnceValue(func() []string {
	d, err := loadSpec()
	if err != nil {
		return nil
	}
	s, _ := d.schemas["AdminAclType"].(map[string]any)
	var out []string
	if e, ok := s["enum"].([]any); ok {
		for _, v := range e {
			if str, ok := v.(string); ok {
				out = append(out, str)
			}
		}
	}
	sort.Strings(out)
	return out
})

// aclValidators checks each ACL against the known names, when the document has them.
func aclValidators() []validator.Set {
	names := adminACLs()
	if len(names) == 0 {
		return nil
	}
	return []validator.Set{setvalidator.ValueStringsAre(stringvalidator.OneOf(names...))}
}

func (r *adminAPIKeyResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_admin_api_key"
}

func (r *adminAPIKeyResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "An admin API key. Fluxer shows the key once, when it is created, so the provider keeps it in state as the sensitive `key` attribute: protect the state accordingly. " +
			"Renaming the key or changing its ACLs updates it in place and never rotates it; replace the resource to rotate. A key can only hold ACLs the provider's own key holds. " +
			"Fluxer lists only the keys created by the admin the provider's key belongs to, so only those can be managed or imported.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Key ID.",
				Computed:            true,
				PlanModifiers:       keep,
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Display name.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 100)},
			},
			"acls": schema.SetAttribute{
				MarkdownDescription: "Permissions the key holds, such as `instance:config:view`; `*` grants all. The `fluxer_acls` data source lists them.",
				ElementType:         types.StringType,
				Required:            true,
				Validators:          aclValidators(),
			},
			"expires_in_days": schema.Int64Attribute{
				MarkdownDescription: "Days from creation until the key expires, 1 to 365. Leave unset for a key that never expires. Changing it replaces the key.",
				Optional:            true,
				Validators:          []validator.Int64{int64validator.Between(1, 365)},
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplaceIf(
					func(ctx context.Context, req planmodifier.Int64Request, resp *int64planmodifier.RequiresReplaceIfFuncResponse) {
						// An imported key has no recorded expiry setting: setting one then
						// only records it.
						resp.RequiresReplace = !req.StateValue.IsNull()
					},
					"Replaces the key, unless it was imported and the value was never recorded.",
					"Replaces the key, unless it was imported and the value was never recorded.",
				)},
			},
			"expires_at": schema.StringAttribute{
				MarkdownDescription: "When the key expires (RFC 3339), or null if it never does.",
				Computed:            true,
				PlanModifiers:       keep,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the key was created (RFC 3339).",
				Computed:            true,
				PlanModifiers:       keep,
			},
			"created_by_user_id": schema.StringAttribute{
				MarkdownDescription: "ID of the admin who created the key.",
				Computed:            true,
				PlanModifiers:       keep,
			},
			"key": schema.StringAttribute{
				MarkdownDescription: "The key, to use as `Authorization: Admin <key>`. Only known for keys this resource created: null after an import.",
				Computed:            true,
				Sensitive:           true,
				PlanModifiers:       keep,
			},
		},
	}
}

func (r *adminAPIKeyResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.raw = configureRaw(req, resp)
}

func (r *adminAPIKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan adminAPIKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{
		"name": plan.Name.ValueString(),
		"acls": setStrings(ctx, plan.ACLs, &resp.Diagnostics),
	}
	if !plan.ExpiresInDays.IsNull() {
		body["expires_in_days"] = plan.ExpiresInDays.ValueInt64()
	}
	var created adminAPIKey
	resp.Diagnostics.Append(r.raw.call(ctx, http.MethodPost, "/admin/api-keys", body, &created, "create admin API key")...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = types.StringValue(created.KeyID)
	plan.Key = types.StringValue(created.Key)
	// The create response has no created_by_user_id: read the key back for it.
	found, diags := r.read(ctx, &plan)
	resp.Diagnostics.Append(diags...)
	if !found && !resp.Diagnostics.HasError() {
		resp.Diagnostics.AddError("Admin API key not found", "Fluxer doesn't return key "+created.KeyID+" right after creating it.")
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *adminAPIKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state adminAPIKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found, diags := r.read(ctx, &state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !found {
		resp.State.RemoveResource(ctx) // revoked outside OpenTofu: plan creates a new key
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *adminAPIKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan adminAPIKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{
		"name": plan.Name.ValueString(),
		"acls": setStrings(ctx, plan.ACLs, &resp.Diagnostics),
	}
	var got adminAPIKey
	resp.Diagnostics.Append(r.raw.call(ctx, http.MethodPatch, "/admin/api-keys/"+url.PathEscape(plan.ID.ValueString()), body, &got, "update admin API key")...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.fromAPI(got)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *adminAPIKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state adminAPIKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	status, b, err := r.raw.do(ctx, http.MethodDelete, "/admin/api-keys/"+url.PathEscape(state.ID.ValueString()), nil)
	if err != nil {
		resp.Diagnostics.AddError("Unable to revoke admin API key", err.Error())
		return
	}
	if status != http.StatusOK && status != http.StatusNoContent && status != http.StatusNotFound {
		resp.Diagnostics.AddError("Unable to revoke admin API key", apiError("revoke admin API key", status, b))
	}
}

func (r *adminAPIKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// read refreshes m; false means Fluxer has no such key.
func (r *adminAPIKeyResource) read(ctx context.Context, m *adminAPIKeyModel) (bool, diag.Diagnostics) {
	var got adminAPIKey
	found, diags := r.raw.get(ctx, "/admin/api-keys/"+url.PathEscape(m.ID.ValueString()), &got, "read admin API key")
	if found && !diags.HasError() {
		m.fromAPI(got)
	}
	return found, diags
}

func (m *adminAPIKeyModel) fromAPI(k adminAPIKey) {
	m.ID = types.StringValue(k.KeyID)
	m.Name = types.StringValue(k.Name)
	m.ACLs = stringSet(k.ACLs)
	m.ExpiresAt = types.StringPointerValue(k.ExpiresAt)
	m.CreatedAt = types.StringValue(k.CreatedAt)
	if k.CreatedByUserID != "" {
		m.CreatedByUserID = types.StringValue(k.CreatedByUserID)
	}
}

// call sends a request and decodes a 200 or 201 response into out (if not nil); a 204
// counts as success too.
func (c *rawClient) call(ctx context.Context, method, p string, body, out any, op string) diag.Diagnostics {
	var diags diag.Diagnostics
	status, b, err := c.do(ctx, method, p, body)
	if err != nil {
		diags.AddError("Unable to "+op, err.Error())
		return diags
	}
	if status != http.StatusOK && status != http.StatusCreated && status != http.StatusNoContent {
		diags.AddError("Unable to "+op, apiError(op, status, b))
		return diags
	}
	if out != nil && status != http.StatusNoContent {
		if err := decodeJSON(b, out); err != nil {
			diags.AddError("Unable to "+op, fmt.Sprintf("decoding Fluxer's response: %s", err))
		}
	}
	return diags
}

// get is call for a GET that may find nothing: false for a 404.
func (c *rawClient) get(ctx context.Context, p string, out any, op string) (bool, diag.Diagnostics) {
	var diags diag.Diagnostics
	status, b, err := c.do(ctx, http.MethodGet, p, nil)
	if err != nil {
		diags.AddError("Unable to "+op, err.Error())
		return false, diags
	}
	if status == http.StatusNotFound {
		return false, diags
	}
	if status != http.StatusOK {
		diags.AddError("Unable to "+op, apiError(op, status, b))
		return false, diags
	}
	if err := decodeJSON(b, out); err != nil {
		diags.AddError("Unable to "+op, fmt.Sprintf("decoding Fluxer's response: %s", err))
		return false, diags
	}
	return true, diags
}
