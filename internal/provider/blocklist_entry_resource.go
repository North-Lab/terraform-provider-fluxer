package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                   = &blocklistEntryResource{}
	_ resource.ResourceWithConfigure      = &blocklistEntryResource{}
	_ resource.ResourceWithImportState    = &blocklistEntryResource{}
	_ resource.ResourceWithValidateConfig = &blocklistEntryResource{}
)

// blocklistDef is one of Fluxer's blocklists: the field POST takes the value in (an array
// for the bulk-shaped lists), the optional fields its entries store, and whether PATCH
// can rewrite those fields.
type blocklistDef struct {
	valueField string
	array      bool
	scoped     bool
	fields     []string
	updatable  bool
}

var blocklists = map[string]blocklistDef{
	"ip":                {valueField: "ip", fields: []string{"duration_hours"}},
	"email":             {valueField: "email"},
	"phrase":            {valueField: "phrase"},
	"url":               {valueField: "url", fields: []string{"category", "severity", "source_url", "notes"}, updatable: true},
	"url-domain":        {valueField: "domain", fields: []string{"match_subdomains", "category", "severity", "source_url", "notes"}, updatable: true},
	"file-sha":          {valueField: "sha256_hex", fields: []string{"category", "severity", "content_type", "source_url", "notes"}, updatable: true},
	"avatar-hash":       {valueField: "hashes", array: true, fields: []string{"category", "severity", "source_url", "reason", "notes"}, updatable: true},
	"profile-substring": {valueField: "substrings", array: true, scoped: true, fields: []string{"reason", "notes"}, updatable: true},
}

func (d blocklistDef) has(field string) bool {
	for _, f := range d.fields {
		if f == field {
			return true
		}
	}
	return false
}

func blocklistNames() []string {
	out := make([]string, 0, len(blocklists))
	for n := range blocklists {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func NewBlocklistEntryResource() resource.Resource { return &blocklistEntryResource{} }

type blocklistEntryResource struct {
	raw *rawClient
}

type blocklistEntryModel struct {
	ID              types.String `tfsdk:"id"`
	ListType        types.String `tfsdk:"list_type"`
	Value           types.String `tfsdk:"value"`
	Scope           types.String `tfsdk:"scope"`
	StoredValue     types.String `tfsdk:"stored_value"`
	DurationHours   types.Int64  `tfsdk:"duration_hours"`
	MatchSubdomains types.Bool   `tfsdk:"match_subdomains"`
	Category        types.String `tfsdk:"category"`
	Severity        types.Int64  `tfsdk:"severity"`
	SourceURL       types.String `tfsdk:"source_url"`
	ContentType     types.String `tfsdk:"content_type"`
	Reason          types.String `tfsdk:"reason"`
	Notes           types.String `tfsdk:"notes"`
	ExpiresAt       types.String `tfsdk:"expires_at"`
	CreatedAt       types.String `tfsdk:"created_at"`
}

// blocklistEntry is an entry as the list endpoint returns it.
type blocklistEntry struct {
	Value           string  `json:"value"`
	Scope           *string `json:"scope"`
	Category        *string `json:"category"`
	Severity        *int64  `json:"severity"`
	SourceURL       *string `json:"source_url"`
	Notes           *string `json:"notes"`
	ContentType     *string `json:"content_type"`
	MatchSubdomains *bool   `json:"match_subdomains"`
	Reason          *string `json:"reason"`
	ExpiresAt       *string `json:"expires_at"`
	CreatedAt       *string `json:"created_at"`
}

func (r *blocklistEntryResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_blocklist_entry"
}

func (r *blocklistEntryResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	keepS := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	replaceS := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	optS := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Optional: true, Computed: true, PlanModifiers: keepS}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "One entry on one of Fluxer's blocklists. Fluxer stores values in a canonical form (lower case, IP addresses and URLs normalised); `value` keeps your spelling and `stored_value` shows Fluxer's. " +
			"On the `url`, `url-domain`, `file-sha`, `avatar-hash` and `profile-substring` lists the stored fields change in place; anything else replaces the entry. " +
			"Fluxer can't look an entry up directly, so reading one pages through its list. An entry removed in the admin panel, or an `ip` entry that expired, is added again on the next apply.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "`<list_type>/<stored_value>`, or `profile-substring/<scope>/<stored_value>`.",
				Computed:            true,
				PlanModifiers:       keepS,
			},
			"list_type": schema.StringAttribute{
				MarkdownDescription: "The blocklist.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(blocklistNames()...)},
				PlanModifiers:       replaceS,
			},
			"value": schema.StringAttribute{
				MarkdownDescription: "What to block: an IP address or CIDR range (`ip`), an address or `@domain` (`email`), a phrase, an absolute URL, a domain or `*` pattern (`url-domain`), a SHA-256 in hex (`file-sha`), an avatar hash, or a substring (`profile-substring`).",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 2048)},
				PlanModifiers:       replaceS,
			},
			"scope": schema.StringAttribute{
				MarkdownDescription: "Profile field a `profile-substring` entry applies to; required there and not allowed on other lists.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.OneOf("username", "global_name", "nickname", "bio", "pronouns")},
				PlanModifiers:       replaceS,
			},
			"stored_value": schema.StringAttribute{
				MarkdownDescription: "The value as Fluxer stores it.",
				Computed:            true,
				PlanModifiers:       keepS,
			},
			"duration_hours": schema.Int64Attribute{
				MarkdownDescription: "`ip` only: hours until the ban expires and Fluxer removes it. Leave unset for a permanent ban. Changing it replaces the entry.",
				Optional:            true,
				Validators:          []validator.Int64{int64validator.Between(1, 8760)},
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"match_subdomains": schema.BoolAttribute{
				MarkdownDescription: "`url-domain` only: whether subdomains are covered too. Fluxer's default is `true`.",
				Optional:            true, Computed: true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"category": optS("`url`, `url-domain`, `file-sha` and `avatar-hash`: a category or source slug. Fluxer's default is `manual`."),
			"severity": schema.Int64Attribute{
				MarkdownDescription: "`url`, `url-domain`, `file-sha` and `avatar-hash`: a severity label, 0 allow, 1 warn, 2 block, 3 block and report. Informational: every entry blocks. Fluxer's default is 2.",
				Optional:            true, Computed: true,
				Validators:    []validator.Int64{int64validator.Between(0, 3)},
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"source_url":   optS("`url`, `url-domain`, `file-sha` and `avatar-hash`: the upstream feed the entry came from."),
			"content_type": optS("`file-sha` only: a MIME type hint."),
			"reason":       optS("`avatar-hash` and `profile-substring`: the reason for the entry."),
			"notes":        optS("Lists with stored fields: internal notes."),
			"expires_at": schema.StringAttribute{
				MarkdownDescription: "When an `ip` entry expires, or null.",
				Computed:            true,
				PlanModifiers:       keepS,
			},
			"created_at": schema.StringAttribute{
				// No UseStateForUnknown: Fluxer rewrites the row on PATCH, renewing it.
				MarkdownDescription: "When the entry was added or its stored fields last changed, or null if Fluxer doesn't know.",
				Computed:            true,
			},
		},
	}
}

// optionalFields maps each list-specific attribute to its model value.
func (m *blocklistEntryModel) optionalFields() map[string]interface{ IsNull() bool } {
	return map[string]interface{ IsNull() bool }{
		"duration_hours": m.DurationHours, "match_subdomains": m.MatchSubdomains, "category": m.Category,
		"severity": m.Severity, "source_url": m.SourceURL, "content_type": m.ContentType,
		"reason": m.Reason, "notes": m.Notes,
	}
}

func (r *blocklistEntryResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m blocklistEntryModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || m.ListType.IsUnknown() || m.ListType.IsNull() {
		return
	}
	def := blocklists[m.ListType.ValueString()]
	if def.scoped && m.Scope.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("scope"), "Missing scope", "A profile-substring entry needs a scope.")
	}
	if !def.scoped && !m.Scope.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("scope"), "Scope not allowed", "Only profile-substring entries have a scope.")
	}
	for name, v := range m.optionalFields() {
		if !v.IsNull() && !def.has(name) {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Attribute not allowed on this list",
				fmt.Sprintf("Entries on the %s blocklist don't store %s.", m.ListType.ValueString(), name))
		}
	}
}

func (r *blocklistEntryResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.raw = configureRaw(req, resp)
}

// fieldsBody is the stored fields of an entry, for POST and PATCH: every one the list has
// and the model knows.
func (m *blocklistEntryModel) fieldsBody(def blocklistDef, withDuration bool) map[string]any {
	body := map[string]any{}
	set := func(name string, known bool, v any) {
		if known && def.has(name) {
			body[name] = v
		}
	}
	known := func(v interface {
		IsNull() bool
		IsUnknown() bool
	}) bool {
		return !v.IsNull() && !v.IsUnknown()
	}
	if withDuration {
		set("duration_hours", known(m.DurationHours), m.DurationHours.ValueInt64())
	}
	set("match_subdomains", known(m.MatchSubdomains), m.MatchSubdomains.ValueBool())
	set("category", known(m.Category), m.Category.ValueString())
	set("severity", known(m.Severity), m.Severity.ValueInt64())
	set("source_url", known(m.SourceURL), m.SourceURL.ValueString())
	set("content_type", known(m.ContentType), m.ContentType.ValueString())
	set("reason", known(m.Reason), m.Reason.ValueString())
	set("notes", known(m.Notes), m.Notes.ValueString())
	return body
}

func (r *blocklistEntryResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan blocklistEntryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	list := plan.ListType.ValueString()
	def := blocklists[list]
	body := plan.fieldsBody(def, true)
	if def.array {
		body[def.valueField] = []string{plan.Value.ValueString()}
	} else {
		body[def.valueField] = plan.Value.ValueString()
	}
	if def.scoped {
		body["scope"] = plan.Scope.ValueString()
	}
	resp.Diagnostics.Append(r.raw.call(ctx, http.MethodPost, blocklistPath(list), body, nil, "add blocklist entry")...)
	if resp.Diagnostics.HasError() {
		return
	}
	e, diags := r.find(ctx, list, plan.Scope.ValueString(), plan.Value.ValueString())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if e == nil {
		resp.Diagnostics.AddError("Blocklist entry not found after adding it",
			fmt.Sprintf("Fluxer accepted %q on the %s blocklist but no entry matches it: Fluxer may store it in a form the provider doesn't recognise. Write the value as Fluxer lists it in the admin panel.", plan.Value.ValueString(), list))
		return
	}
	plan.fromAPI(*e)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *blocklistEntryResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state blocklistEntryModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	want := state.StoredValue.ValueString()
	if want == "" {
		want = state.Value.ValueString()
	}
	e, diags := r.find(ctx, state.ListType.ValueString(), state.Scope.ValueString(), want)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if e == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(*e)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *blocklistEntryResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan blocklistEntryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	list := plan.ListType.ValueString()
	def := blocklists[list]
	if !def.updatable {
		resp.Diagnostics.AddError("Blocklist entry can't be updated", "The "+list+" blocklist doesn't support updates; the provider should have planned a replacement.")
		return
	}
	// PATCH replaces every stored field, so send them all.
	body := plan.fieldsBody(def, false)
	if def.scoped {
		body["scope"] = plan.Scope.ValueString()
	}
	resp.Diagnostics.Append(r.raw.call(ctx, http.MethodPatch, blocklistPath(list)+"/"+url.PathEscape(plan.StoredValue.ValueString()), body, nil, "update blocklist entry")...)
	if resp.Diagnostics.HasError() {
		return
	}
	e, diags := r.find(ctx, list, plan.Scope.ValueString(), plan.StoredValue.ValueString())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if e == nil {
		resp.Diagnostics.AddError("Blocklist entry not found", "Fluxer doesn't list "+plan.StoredValue.ValueString()+" right after updating it.")
		return
	}
	plan.fromAPI(*e)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *blocklistEntryResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state blocklistEntryModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p := blocklistPath(state.ListType.ValueString()) + "/" + url.PathEscape(state.StoredValue.ValueString())
	if !state.Scope.IsNull() {
		p += "?scope=" + url.QueryEscape(state.Scope.ValueString())
	}
	status, b, err := r.raw.do(ctx, http.MethodDelete, p, nil)
	if err != nil {
		resp.Diagnostics.AddError("Unable to remove blocklist entry", err.Error())
		return
	}
	if status != http.StatusOK && status != http.StatusNoContent && status != http.StatusNotFound {
		resp.Diagnostics.AddError("Unable to remove blocklist entry", apiError("remove blocklist entry", status, b))
	}
}

// ImportState takes <list_type>/<value>, or profile-substring/<scope>/<value>.
func (r *blocklistEntryResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	list, rest, ok := strings.Cut(req.ID, "/")
	def, known := blocklists[list]
	if !ok || !known || rest == "" {
		resp.Diagnostics.AddError("Invalid import ID", "Expected <list_type>/<value> or profile-substring/<scope>/<value>, with list_type one of "+strings.Join(blocklistNames(), ", ")+".")
		return
	}
	if def.scoped {
		scope, value, ok := strings.Cut(rest, "/")
		if !ok || value == "" {
			resp.Diagnostics.AddError("Invalid import ID", "A profile-substring entry is imported as profile-substring/<scope>/<value>.")
			return
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("scope"), scope)...)
		rest = value
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("list_type"), list)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("value"), rest)...)
}

func blocklistPath(list string) string {
	return "/admin/blocklists/" + url.PathEscape(list) + "/entries"
}

// find pages through a list for the entry whose stored value matches value: exactly, or
// in canonical form.
func (r *blocklistEntryResource) find(ctx context.Context, list, scope, value string) (*blocklistEntry, diag.Diagnostics) {
	var diags diag.Diagnostics
	want := canonicalBlocklistValue(list, value)
	var fallback *blocklistEntry
	after := ""
	for range 10000 {
		q := url.Values{"limit": {"200"}}
		if after != "" {
			q.Set("after", after)
		}
		if scope != "" {
			q.Set("scope", scope)
		}
		var page struct {
			Items     []blocklistEntry `json:"items"`
			HasMore   bool             `json:"has_more"`
			NextAfter *string          `json:"next_after"`
		}
		diags.Append(r.raw.call(ctx, http.MethodGet, blocklistPath(list)+"?"+q.Encode(), nil, &page, "list blocklist entries")...)
		if diags.HasError() {
			return nil, diags
		}
		for i := range page.Items {
			e := &page.Items[i]
			if e.Value == value {
				return e, diags
			}
			if fallback == nil && canonicalBlocklistValue(list, e.Value) == want {
				fallback = e
			}
		}
		if !page.HasMore || page.NextAfter == nil || *page.NextAfter == "" {
			break
		}
		after = *page.NextAfter
	}
	return fallback, diags
}

// canonicalBlocklistValue approximates Fluxer's canonical form, to recognise a value
// after Fluxer stored it: IP addresses and ranges normalised, everything else lower case
// without surrounding space or a trailing dot or slash.
func canonicalBlocklistValue(list, v string) string {
	v = strings.TrimSpace(v)
	if list == "ip" {
		if p, err := netip.ParsePrefix(v); err == nil {
			p = p.Masked()
			if p.IsSingleIP() {
				return p.Addr().Unmap().String()
			}
			return p.String()
		}
		if a, err := netip.ParseAddr(v); err == nil {
			return a.Unmap().String()
		}
	}
	return strings.TrimRight(strings.ToLower(v), "./")
}

func (m *blocklistEntryModel) fromAPI(e blocklistEntry) {
	m.StoredValue = types.StringValue(e.Value)
	if m.Value.IsNull() || m.Value.IsUnknown() {
		m.Value = types.StringValue(e.Value)
	}
	id := m.ListType.ValueString() + "/"
	if e.Scope != nil {
		m.Scope = types.StringValue(*e.Scope)
		id += *e.Scope + "/"
	}
	m.ID = types.StringValue(id + e.Value)
	m.MatchSubdomains = types.BoolPointerValue(e.MatchSubdomains)
	m.Category = types.StringPointerValue(e.Category)
	m.Severity = types.Int64PointerValue(e.Severity)
	m.SourceURL = types.StringPointerValue(e.SourceURL)
	m.ContentType = types.StringPointerValue(e.ContentType)
	m.Reason = types.StringPointerValue(e.Reason)
	m.Notes = types.StringPointerValue(e.Notes)
	m.ExpiresAt = types.StringPointerValue(e.ExpiresAt)
	m.CreatedAt = types.StringPointerValue(e.CreatedAt)
}
