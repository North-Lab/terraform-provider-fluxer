package provider

import (
	"context"
	"math"
	"net/http"
	"sort"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &limitConfigResource{}
	_ resource.ResourceWithConfigure   = &limitConfigResource{}
	_ resource.ResourceWithImportState = &limitConfigResource{}
)

const limitConfigPath = "/admin/limit-config"

func NewLimitConfigResource() resource.Resource { return &limitConfigResource{} }

type limitConfigResource struct {
	raw *rawClient
}

type limitConfigModel struct {
	ID               types.String `tfsdk:"id"`
	TraitDefinitions types.Set    `tfsdk:"trait_definitions"`
	Rules            types.Map    `tfsdk:"rules"`
}

type limitRuleModel struct {
	GuildFeatures types.Set `tfsdk:"guild_features"`
	Traits        types.Set `tfsdk:"traits"`
	Limits        types.Map `tfsdk:"limits"`
}

var limitRuleType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"guild_features": types.SetType{ElemType: types.StringType},
	"traits":         types.SetType{ElemType: types.StringType},
	"limits":         types.MapType{ElemType: types.Int64Type},
}}

// limitDoc is Fluxer's limit configuration response, the parts the provider uses.
type limitDoc struct {
	LimitConfig struct {
		TraitDefinitions []string        `json:"traitDefinitions"`
		Rules            []limitRuleJSON `json:"rules"`
	} `json:"limit_config"`
	Defaults map[string]map[string]float64 `json:"defaults"`
}

type limitRuleJSON struct {
	ID      string             `json:"id"`
	Filters *limitFiltersJSON  `json:"filters,omitempty"`
	Limits  map[string]float64 `json:"limits"`
}

type limitFiltersJSON struct {
	Traits        []string `json:"traits,omitempty"`
	GuildFeatures []string `json:"guildFeatures,omitempty"`
}

// limitKeys are the limit keys the embedded OpenAPI document knows (the metadata the
// limit configuration response requires).
var limitKeys = sync.OnceValue(func() []string {
	d, err := loadSpec()
	if err != nil {
		return nil
	}
	s, _ := d.schemas["LimitConfigGetResponse"].(map[string]any)
	props, _ := s["properties"].(map[string]any)
	meta, _ := props["metadata"].(map[string]any)
	var out []string
	if req, ok := meta["required"].([]any); ok {
		for _, v := range req {
			if k, ok := v.(string); ok {
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
})

func (r *limitConfigResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_limit_config"
}

func (r *limitConfigResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	var keyValidators []validator.Map
	if keys := limitKeys(); len(keys) > 0 {
		keyValidators = []validator.Map{mapvalidator.KeysAre(stringvalidator.OneOf(keys...))}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "The instance's limit configuration: trait definitions and the rules that set each limit. One per instance. " +
			"It is authoritative: write only what differs from Fluxer's defaults. A built-in rule (`default`, `very_large_guild`) takes the limits you list and keeps Fluxer's default for every other key; " +
			"a custom rule you don't list is deleted, and changes made in the admin panel show as drift. Destroying the resource resets the configuration to Fluxer's defaults.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Always `limit-config`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"trait_definitions": schema.SetAttribute{
				MarkdownDescription: "Traits rules can match, as set on users (admin panel > user > traits).",
				ElementType:         types.StringType,
				Optional:            true,
				Computed:            true,
				Default:             setdefault.StaticValue(stringSet(nil)),
			},
			"rules": schema.MapNestedAttribute{
				MarkdownDescription: "Rules by ID. A rule applies to the users and guilds its filters match; the more specific rule wins where several set the same key.",
				Optional:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"guild_features": schema.SetAttribute{
							MarkdownDescription: "Guild features a guild needs for the rule to apply. On a built-in rule, unset keeps Fluxer's filter (`VERY_LARGE_GUILD` on `very_large_guild`).",
							ElementType:         types.StringType,
							Optional:            true,
						},
						"traits": schema.SetAttribute{
							MarkdownDescription: "Traits a user needs for the rule to apply, from `trait_definitions`. On a built-in rule, unset keeps Fluxer's filter.",
							ElementType:         types.StringType,
							Optional:            true,
						},
						"limits": schema.MapAttribute{
							MarkdownDescription: "Limit values by key, such as `max_guilds` or `max_attachment_file_size` (bytes). Toggles (`feature_*`) are 0 or 1.",
							ElementType:         types.Int64Type,
							Required:            true,
							Validators:          keyValidators,
						},
					},
				},
			},
		},
	}
}

func (r *limitConfigResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.raw = configureRaw(req, resp)
}

func (r *limitConfigResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.save(ctx, req.Plan.Get, &resp.State, &resp.Diagnostics)
}

func (r *limitConfigResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.save(ctx, req.Plan.Get, &resp.State, &resp.Diagnostics)
}

func (r *limitConfigResource) save(ctx context.Context, get func(context.Context, any) diag.Diagnostics, state interface {
	Set(context.Context, any) diag.Diagnostics
}, diags *diag.Diagnostics) {
	var plan limitConfigModel
	diags.Append(get(ctx, &plan)...)
	if diags.HasError() {
		return
	}
	rules := map[string]limitRuleModel{}
	if !plan.Rules.IsNull() && !plan.Rules.IsUnknown() {
		diags.Append(plan.Rules.ElementsAs(ctx, &rules, false)...)
	}
	if diags.HasError() {
		return
	}
	// Filters left unset keep what Fluxer has now.
	var current limitDoc
	diags.Append(r.raw.call(ctx, http.MethodGet, limitConfigPath, nil, &current, "read limit configuration")...)
	if diags.HasError() {
		return
	}
	currentFilters := map[string]*limitFiltersJSON{}
	for _, cr := range current.LimitConfig.Rules {
		currentFilters[cr.ID] = cr.Filters
	}
	ids := make([]string, 0, len(rules))
	for id := range rules {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := []limitRuleJSON{}
	for _, id := range ids {
		m := rules[id]
		limits := map[string]int64{}
		diags.Append(m.Limits.ElementsAs(ctx, &limits, false)...)
		rj := limitRuleJSON{ID: id, Limits: map[string]float64{}}
		for k, v := range limits {
			rj.Limits[k] = float64(v)
		}
		filters := &limitFiltersJSON{}
		if _, builtIn := current.Defaults[id]; builtIn && currentFilters[id] != nil {
			*filters = *currentFilters[id] // unset filters on a built-in rule keep Fluxer's
		}
		if known(m.Traits) {
			filters.Traits = setStrings(ctx, m.Traits, diags)
		}
		if known(m.GuildFeatures) {
			filters.GuildFeatures = setStrings(ctx, m.GuildFeatures, diags)
		}
		if len(filters.Traits) > 0 || len(filters.GuildFeatures) > 0 {
			rj.Filters = filters
		}
		out = append(out, rj)
	}
	body := map[string]any{"limit_config": map[string]any{
		"traitDefinitions": setStrings(ctx, plan.TraitDefinitions, diags),
		"rules":            out,
	}}
	if diags.HasError() {
		return
	}
	var doc limitDoc
	diags.Append(r.raw.call(ctx, http.MethodPut, limitConfigPath, body, &doc, "replace limit configuration")...)
	if diags.HasError() {
		return
	}
	diags.Append(plan.fromAPI(doc, rules)...)
	if diags.HasError() {
		return
	}
	diags.Append(state.Set(ctx, &plan)...)
}

func (r *limitConfigResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state limitConfigModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	prior := map[string]limitRuleModel{}
	if !state.Rules.IsNull() && !state.Rules.IsUnknown() {
		resp.Diagnostics.Append(state.Rules.ElementsAs(ctx, &prior, false)...)
	}
	var doc limitDoc
	resp.Diagnostics.Append(r.raw.call(ctx, http.MethodGet, limitConfigPath, nil, &doc, "read limit configuration")...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(state.fromAPI(doc, prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Delete resets the configuration: Fluxer restores the built-in rules and drops the rest.
func (r *limitConfigResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	body := map[string]any{"limit_config": map[string]any{"traitDefinitions": []string{}, "rules": []any{}}}
	resp.Diagnostics.Append(r.raw.call(ctx, http.MethodPut, limitConfigPath, body, nil, "reset limit configuration")...)
}

func (r *limitConfigResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), "limit-config")...)
}

// fromAPI sets m from Fluxer's document. A rule's limits in state are those that differ
// from the default (the built-in rule's, or the default rule's for a custom rule), plus
// any prior lists, so a value written equal to the default stays put. A built-in rule
// with nothing changed and not in prior is left out, as a configuration would.
func (m *limitConfigModel) fromAPI(doc limitDoc, prior map[string]limitRuleModel) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue("limit-config")
	m.TraitDefinitions = stringSet(doc.LimitConfig.TraitDefinitions)
	rules := map[string]attr.Value{}
	for _, rj := range doc.LimitConfig.Rules {
		defaults, builtIn := doc.Defaults[rj.ID]
		if !builtIn {
			defaults = doc.Defaults["default"]
		}
		p, inPrior := prior[rj.ID]
		priorKeys := map[string]bool{}
		if inPrior && known(p.Limits) {
			for k := range p.Limits.Elements() {
				priorKeys[k] = true
			}
		}
		limits := map[string]attr.Value{}
		for k, v := range rj.Limits {
			if d, ok := defaults[k]; !ok || d != v || priorKeys[k] || (!builtIn && !inPrior) {
				limits[k] = types.Int64Value(int64(math.Round(v)))
			}
		}
		if builtIn && len(limits) == 0 && !inPrior {
			continue
		}
		var traits, features []string
		if rj.Filters != nil {
			traits, features = rj.Filters.Traits, rj.Filters.GuildFeatures
		}
		// A filter the configuration leaves unset: on a built-in rule it is Fluxer's own and
		// stays null; on a custom rule it is null when empty, and drift otherwise.
		filter := func(priorSet types.Set, values []string) types.Set {
			if inPrior && !priorSet.IsNull() {
				return stringSet(values)
			}
			if builtIn || len(values) == 0 {
				return types.SetNull(types.StringType)
			}
			return stringSet(values)
		}
		obj, d := types.ObjectValue(limitRuleType.AttrTypes, map[string]attr.Value{
			"guild_features": filter(p.GuildFeatures, features),
			"traits":         filter(p.Traits, traits),
			"limits":         types.MapValueMust(types.Int64Type, limits),
		})
		diags.Append(d...)
		rules[rj.ID] = obj
	}
	if len(rules) == 0 && (m.Rules.IsNull() || m.Rules.IsUnknown()) {
		m.Rules = types.MapNull(limitRuleType)
		return diags
	}
	v, d := types.MapValue(limitRuleType, rules)
	diags.Append(d...)
	m.Rules = v
	return diags
}

// known reports whether a value is neither null nor unknown.
func known(v interface {
	IsNull() bool
	IsUnknown() bool
}) bool {
	return !v.IsNull() && !v.IsUnknown()
}
