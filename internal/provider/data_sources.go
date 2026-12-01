package provider

import (
	"context"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func configureDataSource(req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) *rawClient {
	if req.ProviderData == nil {
		return nil
	}
	pd, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("expected *providerData, got %T", req.ProviderData))
		return nil
	}
	return pd.raw
}

// fluxer_acls: every admin permission the instance knows.

var _ datasource.DataSourceWithConfigure = &aclsDataSource{}

func NewACLsDataSource() datasource.DataSource { return &aclsDataSource{} }

type aclsDataSource struct{ raw *rawClient }

func (d *aclsDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_acls"
}

func (d *aclsDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Every admin permission (ACL) the instance recognises, for `fluxer_admin_api_key` and `fluxer_user_acls`.",
		Attributes: map[string]schema.Attribute{
			"acls": schema.SetAttribute{
				MarkdownDescription: "The permission names.",
				ElementType:         types.StringType,
				Computed:            true,
			},
		},
	}
}

func (d *aclsDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.raw = configureDataSource(req, resp)
}

func (d *aclsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var out struct {
		ACLs []string `json:"acls"`
	}
	resp.Diagnostics.Append(d.raw.call(ctx, http.MethodGet, "/admin/acls", nil, &out, "list admin ACLs")...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("acls"), stringSet(out.ACLs))...)
}

// fluxer_user: one user account, by ID or the provider key's own.

var _ datasource.DataSourceWithConfigure = &userDataSource{}

func NewUserDataSource() datasource.DataSource { return &userDataSource{} }

type userDataSource struct{ raw *rawClient }

type userDataModel struct {
	ID         types.String `tfsdk:"id"`
	Username   types.String `tfsdk:"username"`
	GlobalName types.String `tfsdk:"global_name"`
	Bot        types.Bool   `tfsdk:"bot"`
	System     types.Bool   `tfsdk:"system"`
	ACLs       types.Set    `tfsdk:"acls"`
	Traits     types.Set    `tfsdk:"traits"`
}

func (d *userDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_user"
}

func (d *userDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A user account: its name and admin permissions. Personal details (email, IP addresses, date of birth) are left out. Needs the `user:lookup` permission, except for the provider key's own account.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "User ID. Leave unset for the account the provider's admin API key belongs to.",
				Optional:            true,
				Computed:            true,
			},
			"username":    schema.StringAttribute{MarkdownDescription: "Username.", Computed: true},
			"global_name": schema.StringAttribute{MarkdownDescription: "Display name, if set.", Computed: true},
			"bot":         schema.BoolAttribute{MarkdownDescription: "Whether the account is a bot.", Computed: true},
			"system":      schema.BoolAttribute{MarkdownDescription: "Whether the account is a system account.", Computed: true},
			"acls": schema.SetAttribute{
				MarkdownDescription: "Admin permissions the account holds.",
				ElementType:         types.StringType, Computed: true,
			},
			"traits": schema.SetAttribute{
				MarkdownDescription: "Traits on the account, which limit rules can match.",
				ElementType:         types.StringType, Computed: true,
			},
		},
	}
}

func (d *userDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.raw = configureDataSource(req, resp)
}

func (d *userDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m userDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := "@me"
	if !m.ID.IsNull() {
		id = m.ID.ValueString()
	}
	u, diags := lookupUser(ctx, d.raw, id)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if u == nil {
		resp.Diagnostics.AddError("User not found", "Fluxer has no user "+id+".")
		return
	}
	m.ID = types.StringValue(u.ID)
	m.Username = types.StringValue(u.Username)
	m.GlobalName = types.StringPointerValue(u.GlobalName)
	m.Bot = types.BoolValue(u.Bot)
	m.System = types.BoolValue(u.System)
	m.ACLs = stringSet(u.ACLs)
	m.Traits = stringSet(u.Traits)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
