package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const instanceConfigPath = "/admin/instance/config"

// sectionDef describes one instance configuration resource: a part of Fluxer's instance
// configuration document, at path. Its attributes come from the OpenAPI document: the
// fields that PATCH /admin/instance/config accepts there, less deprecated ones and those
// in exclude.
type sectionDef struct {
	name     string   // resource type suffix, e.g. "instance_sso" for fluxer_instance_sso
	path     []string // where the section sits in the configuration document
	summary  string   // first line of the resource's description
	exclude  []string // field paths relative to the section, e.g. "migrate_identities"
	secrets  []secretDef
	computed []string          // read-only top-level fields of the section's GET form to expose
	renames  map[string]string // top-level fields whose attribute needs another name, such as the reserved "provider"
	describe map[string]string // descriptions for top-level fields the OpenAPI document leaves undescribed
	// onDestroy, if set, is the section body PATCHed on destroy, for a section whose
	// removal means something (the notice). Otherwise destroy leaves Fluxer alone.
	onDestroy map[string]any
}

// secretDef is a write-only secret in a section: path is where PATCH takes it, setFlag
// where GET says whether one is saved (both relative to the section). It becomes the
// attributes <attr>_wo, <attr>_wo_version and <attr>_set, attr being path with the dots
// replaced by underscores.
type secretDef struct {
	path, setFlag string
}

func (s secretDef) attr() string { return strings.ReplaceAll(s.path, ".", "_") }

// instanceSections are the instance configuration resources. Left out on purpose:
// billing, distribution_pricing, domain_migration, gateway_rollout and
// experiment_delivery (Fluxer's hosted service and cluster tuning), integrations
// connection_providers and bluesky keys (lists holding secrets), and app_public setup.
var instanceSections = []sectionDef{
	{
		name: "instance_sso", path: []string{"sso"},
		summary:  "Single sign-on with an OpenID Connect provider.",
		exclude:  []string{"migrate_identities"},
		secrets:  []secretDef{{path: "client_secret", setFlag: "client_secret_set"}},
		computed: []string{"redirect_uri"},
		describe: map[string]string{"redirect_uri": "Callback URL to register with the provider as the client's redirect URI."},
	},
	{name: "instance_auth", path: []string{"auth"}, summary: "Sign-in options: identifier-first sign-in and instant accounts."},
	{name: "instance_registration", path: []string{"registration"}, summary: "How people sign up: the registration mode, admin registration links and allowed email domains."},
	{name: "instance_accounts", path: []string{"accounts"}, summary: "Account rules: date of birth, verification, and the clean-up of unused accounts."},
	{
		name: "instance_captcha", path: []string{"captcha"},
		summary: "The proof-of-work check people solve before sign-up, sign-in and other actions spammers use.",
		renames: map[string]string{"provider": "captcha_provider"},
	},
	{
		name: "instance_policy", path: []string{"policy"},
		summary: "Instance policy: the single community, direct messages, friends, personal notes, the paid tier and community creation.",
		exclude: []string{"single_community_add_members", "direct_messages_locked"},
	},
	{name: "instance_media", path: []string{"media"}, summary: "Media handling: attachment decay and proxying attachment links through the API."},
	{
		name: "instance_notice", path: []string{"notice"},
		summary:   "The notice shown to everyone on the instance.",
		onDestroy: map[string]any{"message": nil},
	},
	{name: "instance_voice_p2p", path: []string{"voice_p2p"}, summary: "Peer-to-peer calls and their rollout."},
	{name: "instance_guild_visits", path: []string{"guild_visits"}, summary: "Community previews before joining, and their rollout."},
	{name: "instance_push_relay", path: []string{"push_relay"}, summary: "Consent to the push relay privacy notice, which the Fluxer mobile apps need for push notifications."},
	{
		name: "instance_email", path: []string{"integrations", "email"},
		summary: "How the instance sends email, over SMTP.",
		secrets: []secretDef{{path: "smtp.password", setFlag: "smtp.password_set"}},
	},
	{
		name: "instance_gif", path: []string{"integrations", "gif"},
		summary: "The GIF picker's KLIPY API key.",
		secrets: []secretDef{{path: "klipy_api_key", setFlag: "klipy_api_key_set"}},
	},
	{
		name: "instance_youtube", path: []string{"integrations", "youtube"},
		summary: "The YouTube Data API key that link previews use.",
		secrets: []secretDef{{path: "api_key", setFlag: "api_key_set"}},
	},
	{
		name: "instance_bluesky", path: []string{"integrations", "bluesky"},
		summary: "Connecting Bluesky accounts to profiles. The signing keys aren't managed here.",
		exclude: []string{"keys"},
	},
	{name: "instance_branding", path: []string{"app_public", "branding"}, summary: "Branding in the apps: the product name, images, colours, custom CSS and trusted domains."},
	{name: "instance_legal", path: []string{"app_public", "legal"}, summary: "Links to the terms of service, privacy policy and community guidelines."},
}

var (
	_ resource.Resource                = &instanceSectionResource{}
	_ resource.ResourceWithConfigure   = &instanceSectionResource{}
	_ resource.ResourceWithImportState = &instanceSectionResource{}
)

type instanceSectionResource struct {
	def      sectionDef
	fields   []*field // settable, from the PATCH body
	computed []*field // read-only, from the GET response
	err      error    // building the fields failed (reported by Schema)
	raw      *rawClient
}

func newInstanceSectionResource(def sectionDef) resource.Resource {
	r := &instanceSectionResource{def: def}
	r.fields, r.computed, _, r.err = buildSection(def)
	return r
}

// buildSection reads a section's fields from the OpenAPI document. dropped lists fields
// the schema has that the provider can't express.
func buildSection(def sectionDef) (fields, computed []*field, dropped []string, err error) {
	doc, err := loadSpec()
	if err != nil {
		return nil, nil, nil, err
	}
	req, err := doc.requestBody(instanceConfigPath, "patch")
	if err != nil {
		return nil, nil, nil, err
	}
	resp, err := doc.responseBody(instanceConfigPath, "get")
	if err != nil {
		return nil, nil, nil, err
	}
	for _, p := range def.path {
		var ok1, ok2 bool
		req, ok1 = doc.child(req, p)
		resp, ok2 = doc.child(resp, p)
		if !ok1 || !ok2 {
			return nil, nil, nil, fmt.Errorf("the admin OpenAPI document has no %q in the instance configuration", strings.Join(def.path, "."))
		}
	}
	skip := map[string]bool{}
	for _, e := range def.exclude {
		skip[e] = true
	}
	for _, s := range def.secrets {
		skip[s.path] = true
	}
	fields = doc.fieldsOf(req, "", func(p string) bool { return skip[p] }, &dropped)
	want := map[string]bool{}
	for _, c := range def.computed {
		want[c] = true
	}
	computed = doc.fieldsOf(resp, "", func(p string) bool { return !want[strings.SplitN(p, ".", 2)[0]] }, &dropped)
	if len(computed) != len(def.computed) {
		return nil, nil, nil, fmt.Errorf("%s: computed fields %v not all in the GET schema", def.name, def.computed)
	}
	if len(fields) == 0 && len(def.secrets) == 0 {
		return nil, nil, nil, fmt.Errorf("%s: no settable fields", def.name)
	}
	for _, f := range fields {
		if n, ok := def.renames[f.name]; ok {
			f.tfName = n
		}
	}
	for _, f := range append(fields[:len(fields):len(fields)], computed...) {
		if d, ok := def.describe[f.name]; ok && f.desc == "" {
			f.desc = d
		}
	}
	return fields, computed, dropped, nil
}

func (r *instanceSectionResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.def.name
}

func (r *instanceSectionResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	if r.err != nil {
		resp.Diagnostics.AddError("Unable to build the schema from the admin OpenAPI document", r.err.Error())
		return
	}
	section := strings.Join(r.def.path, ".")
	attrs := managedAttrs(r.fields, false)
	attrs["id"] = schema.StringAttribute{
		MarkdownDescription: fmt.Sprintf("Always `%s`, the section's place in the instance configuration.", section),
		Computed:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
	for _, f := range r.computed {
		attrs[f.tfName] = f.computedAttr()
	}
	for _, s := range r.def.secrets {
		a := s.attr()
		attrs[a+"_wo"] = schema.StringAttribute{
			MarkdownDescription: fmt.Sprintf("`%s`, write-only: sent to Fluxer and never stored in state or plans (OpenTofu 1.11 or later). Sent on create and whenever `%s_wo_version` changes.", s.path, a),
			Optional:            true, Sensitive: true, WriteOnly: true,
		}
		attrs[a+"_wo_version"] = schema.StringAttribute{
			MarkdownDescription: fmt.Sprintf("Any value that changes when `%s_wo` does, such as a hash of it or a counter. A change sends the secret again.", a),
			Optional:            true,
		}
		attrs[a+"_set"] = schema.BoolAttribute{
			MarkdownDescription: fmt.Sprintf("Whether Fluxer has a `%s` saved. Fluxer never returns the secret itself.", s.path),
			Computed:            true,
		}
	}
	destroy := "Destroying the resource only removes it from state: the settings stay as they are."
	if r.def.onDestroy != nil {
		destroy = "Destroying the resource removes it from Fluxer too."
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: r.def.summary + "\n\n" + fmt.Sprintf(
			"Manages the `%s` section of the instance configuration (admin panel > Instance configuration). "+
				"Only the attributes you set are managed: Fluxer keeps its own value for the others, and they show "+
				"in state without being enforced. %s Needs an admin API key with `instance:config:view` and "+
				"`instance:config:update`.",
			section, destroy),
		Attributes: attrs,
	}
}

func (r *instanceSectionResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.raw = configureRaw(req, resp)
}

// objectValues reads a whole config, plan or state into its attribute values.
func objectValues(ctx context.Context, t attr.Type, raw tftypes.Value, diags *diag.Diagnostics) map[string]attr.Value {
	v, err := t.ValueFromTerraform(ctx, raw)
	if err != nil {
		diags.AddError("Unable to read the configuration", err.Error())
		return nil
	}
	o, ok := v.(types.Object)
	if !ok {
		diags.AddError("Unable to read the configuration", fmt.Sprintf("expected an object, got %T", v))
		return nil
	}
	if o.IsNull() || o.IsUnknown() {
		return map[string]attr.Value{}
	}
	return o.Attributes()
}

func (r *instanceSectionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	cfg := objectValues(ctx, req.Config.Schema.Type(), req.Config.Raw, &resp.Diagnostics)
	plan := objectValues(ctx, req.Plan.Schema.Type(), req.Plan.Raw, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	r.save(ctx, cfg, plan, nil, &resp.State, &resp.Diagnostics)
}

func (r *instanceSectionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	cfg := objectValues(ctx, req.Config.Schema.Type(), req.Config.Raw, &resp.Diagnostics)
	plan := objectValues(ctx, req.Plan.Schema.Type(), req.Plan.Raw, &resp.Diagnostics)
	prior := objectValues(ctx, req.State.Schema.Type(), req.State.Raw, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	r.save(ctx, cfg, plan, prior, &resp.State, &resp.Diagnostics)
}

// save PATCHes the configured fields (and any secret due) and stores the result. prior is
// nil on create.
func (r *instanceSectionResource) save(ctx context.Context, cfg, plan, prior map[string]attr.Value, state *tfsdk.State, diags *diag.Diagnostics) {
	body := objectToJSON(ctx, r.fields, cfg)
	for _, s := range r.def.secrets {
		a := s.attr()
		secret, _ := cfg[a+"_wo"].(types.String)
		if secret.IsNull() || secret.IsUnknown() {
			continue
		}
		if prior != nil && plan[a+"_wo_version"].Equal(prior[a+"_wo_version"]) {
			continue
		}
		setDotted(body, s.path, secret.ValueString())
	}
	var doc any = body
	for i := len(r.def.path) - 1; i >= 0; i-- {
		doc = map[string]any{r.def.path[i]: doc}
	}
	status, out, err := r.raw.do(ctx, http.MethodPatch, instanceConfigPath, doc)
	if err != nil {
		diags.AddError("Unable to update the instance configuration", err.Error())
		return
	}
	if status != http.StatusOK {
		diags.AddError("Unable to update the instance configuration", apiError("PATCH "+instanceConfigPath, status, out))
		return
	}
	var full map[string]any
	if err := decodeJSON(out, &full); err != nil {
		diags.AddError("Unable to read Fluxer's response", err.Error())
		return
	}
	if w, ok := full["warnings"].([]any); ok {
		for _, line := range w {
			diags.AddWarning("Fluxer saved the configuration with a warning", fmt.Sprint(line))
		}
	}
	r.store(ctx, full, plan, state, diags)
}

// store writes the section, as Fluxer returned it in a full configuration document, to
// state. versions is the plan (on apply) or the prior state (on refresh): secret versions
// come from it, and values Fluxer only respelled keep its spelling.
func (r *instanceSectionResource) store(ctx context.Context, full map[string]any, versions map[string]attr.Value, state *tfsdk.State, diags *diag.Diagnostics) {
	var cur any = full
	for _, p := range r.def.path {
		m, _ := cur.(map[string]any)
		cur = m[p]
	}
	sec, ok := cur.(map[string]any)
	switch {
	case cur == nil:
		sec = map[string]any{} // an unset section, such as notice with no notice: every field null
	case !ok:
		diags.AddError("Unexpected instance configuration", fmt.Sprintf("Fluxer's %q is a %T, not an object.", strings.Join(r.def.path, "."), cur))
		return
	}
	vals := map[string]attr.Value{"id": types.StringValue(strings.Join(r.def.path, "."))}
	for _, list := range [][]*field{r.fields, r.computed} {
		for _, f := range list {
			v, err := f.fromJSON(sec[f.name])
			if err != nil {
				diags.AddError("Unexpected instance configuration", err.Error())
				return
			}
			vals[f.tfName] = f.keepSpelling(v, versions[f.tfName])
		}
	}
	for _, s := range r.def.secrets {
		a := s.attr()
		vals[a+"_wo"] = types.StringNull()
		vals[a+"_wo_version"] = types.StringNull()
		if v, ok := versions[a+"_wo_version"].(types.String); ok {
			vals[a+"_wo_version"] = v
		}
		set, _ := getDotted(sec, s.setFlag).(bool)
		vals[a+"_set"] = types.BoolValue(set)
	}
	ot, ok := state.Schema.Type().(basetypes.ObjectType)
	if !ok {
		diags.AddError("Unexpected schema type", fmt.Sprintf("%T", state.Schema.Type()))
		return
	}
	obj, d := types.ObjectValue(ot.AttrTypes, vals)
	diags.Append(d...)
	if diags.HasError() {
		return
	}
	tv, err := obj.ToTerraformValue(ctx)
	if err != nil {
		diags.AddError("Unable to store the instance configuration", err.Error())
		return
	}
	state.Raw = tv
}

func (r *instanceSectionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	prior := objectValues(ctx, req.State.Schema.Type(), req.State.Raw, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	status, out, err := r.raw.do(ctx, http.MethodGet, instanceConfigPath, nil)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read the instance configuration", err.Error())
		return
	}
	if status != http.StatusOK {
		resp.Diagnostics.AddError("Unable to read the instance configuration", apiError("GET "+instanceConfigPath, status, out))
		return
	}
	var full map[string]any
	if err := decodeJSON(out, &full); err != nil {
		resp.Diagnostics.AddError("Unable to read Fluxer's response", err.Error())
		return
	}
	r.store(ctx, full, prior, &resp.State, &resp.Diagnostics)
}

// Delete leaves Fluxer alone unless the section has an onDestroy body: a configuration
// section can't be deleted, and resetting it would guess at defaults.
func (r *instanceSectionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.def.onDestroy == nil {
		return
	}
	var doc any = r.def.onDestroy
	for i := len(r.def.path) - 1; i >= 0; i-- {
		doc = map[string]any{r.def.path[i]: doc}
	}
	status, out, err := r.raw.do(ctx, http.MethodPatch, instanceConfigPath, doc)
	if err != nil {
		resp.Diagnostics.AddError("Unable to update the instance configuration", err.Error())
		return
	}
	if status != http.StatusOK {
		resp.Diagnostics.AddError("Unable to update the instance configuration", apiError("PATCH "+instanceConfigPath, status, out))
	}
}

// ImportState accepts any ID: there's one of each section.
func (r *instanceSectionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), strings.Join(r.def.path, "."))...)
}

func setDotted(m map[string]any, dotted string, v any) {
	parts := strings.Split(dotted, ".")
	for _, p := range parts[:len(parts)-1] {
		next, ok := m[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[p] = next
		}
		m = next
	}
	m[parts[len(parts)-1]] = v
}

func getDotted(m map[string]any, dotted string) any {
	var cur any = m
	for _, p := range strings.Split(dotted, ".") {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[p]
	}
	return cur
}
