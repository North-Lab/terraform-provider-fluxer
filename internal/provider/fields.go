package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/float64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// attrType is the field's value type.
func (f *field) attrType() attr.Type {
	switch f.kind {
	case kindBool:
		return types.BoolType
	case kindInt:
		return types.Int64Type
	case kindFloat:
		return types.Float64Type
	case kindStringSet:
		return types.SetType{ElemType: types.StringType}
	case kindObject:
		return types.ObjectType{AttrTypes: attrTypes(f.children)}
	case kindObjectList:
		return types.ListType{ElemType: types.ObjectType{AttrTypes: attrTypes(f.children)}}
	default:
		return types.StringType
	}
}

func attrTypes(fields []*field) map[string]attr.Type {
	m := make(map[string]attr.Type, len(fields))
	for _, f := range fields {
		m[f.tfName] = f.attrType()
	}
	return m
}

func (f *field) description() string {
	d := f.desc
	if d != "" && !strings.HasSuffix(d, ".") {
		d += "."
	}
	if len(f.enum) > 0 {
		quoted := make([]string, len(f.enum))
		for i, e := range f.enum {
			quoted[i] = "`" + e + "`"
		}
		d = strings.TrimSpace(d + " One of " + strings.Join(quoted, ", ") + ".")
	}
	return d
}

// managedAttr is the schema of a settable field. Every one is optional and computed: a
// field left out of the configuration keeps whatever Fluxer has (and isn't enforced),
// and its prior value stands in the plan. Fields inside list elements are plain, since
// the whole list is sent and must come back as written.
func (f *field) managedAttr(inList bool) schema.Attribute {
	opt, comp, req := !inList || !f.required, !inList, inList && f.required
	desc := f.description()
	switch f.kind {
	case kindBool:
		a := schema.BoolAttribute{MarkdownDescription: desc, Optional: opt, Computed: comp, Required: req}
		if comp {
			a.PlanModifiers = []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}
		}
		return a
	case kindInt:
		a := schema.Int64Attribute{MarkdownDescription: desc, Optional: opt, Computed: comp, Required: req}
		if comp {
			a.PlanModifiers = []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}
		}
		return a
	case kindFloat:
		a := schema.Float64Attribute{MarkdownDescription: desc, Optional: opt, Computed: comp, Required: req}
		if comp {
			a.PlanModifiers = []planmodifier.Float64{float64planmodifier.UseStateForUnknown()}
		}
		return a
	case kindStringSet:
		a := schema.SetAttribute{MarkdownDescription: desc, ElementType: types.StringType, Optional: opt, Computed: comp, Required: req}
		if comp {
			a.PlanModifiers = []planmodifier.Set{setplanmodifier.UseStateForUnknown()}
		}
		return a
	case kindObject:
		a := schema.SingleNestedAttribute{MarkdownDescription: desc, Attributes: managedAttrs(f.children, inList), Optional: opt, Computed: comp, Required: req}
		if comp {
			a.PlanModifiers = []planmodifier.Object{objectplanmodifier.UseStateForUnknown()}
		}
		return a
	case kindObjectList:
		a := schema.ListNestedAttribute{
			MarkdownDescription: desc + " Sent as a whole: the list replaces Fluxer's.",
			NestedObject:        schema.NestedAttributeObject{Attributes: managedAttrs(f.children, true)},
			Optional:            opt, Computed: comp, Required: req,
		}
		if comp {
			a.PlanModifiers = []planmodifier.List{listplanmodifier.UseStateForUnknown()}
		}
		return a
	default:
		a := schema.StringAttribute{MarkdownDescription: desc, Optional: opt, Computed: comp, Required: req}
		if comp {
			a.PlanModifiers = []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
		}
		if len(f.enum) > 0 {
			a.Validators = []validator.String{stringvalidator.OneOf(f.enum...)}
		}
		return a
	}
}

func managedAttrs(fields []*field, inList bool) map[string]schema.Attribute {
	m := make(map[string]schema.Attribute, len(fields))
	for _, f := range fields {
		m[f.tfName] = f.managedAttr(inList)
	}
	return m
}

// computedAttr is the schema of a read-only field, such as the SSO redirect URI.
func (f *field) computedAttr() schema.Attribute {
	desc := f.description()
	switch f.kind {
	case kindBool:
		return schema.BoolAttribute{MarkdownDescription: desc, Computed: true}
	case kindInt:
		return schema.Int64Attribute{MarkdownDescription: desc, Computed: true}
	case kindFloat:
		return schema.Float64Attribute{MarkdownDescription: desc, Computed: true}
	case kindStringSet:
		return schema.SetAttribute{MarkdownDescription: desc, ElementType: types.StringType, Computed: true}
	case kindObject:
		attrs := map[string]schema.Attribute{}
		for _, c := range f.children {
			attrs[c.tfName] = c.computedAttr()
		}
		return schema.SingleNestedAttribute{MarkdownDescription: desc, Attributes: attrs, Computed: true}
	case kindObjectList:
		attrs := map[string]schema.Attribute{}
		for _, c := range f.children {
			attrs[c.tfName] = c.computedAttr()
		}
		return schema.ListNestedAttribute{MarkdownDescription: desc, NestedObject: schema.NestedAttributeObject{Attributes: attrs}, Computed: true}
	default:
		return schema.StringAttribute{MarkdownDescription: desc, Computed: true}
	}
}

// fromJSON converts a decoded JSON value (numbers as json.Number) to the field's type.
// A missing or null value is a typed null.
func (f *field) fromJSON(v any) (attr.Value, error) {
	if v == nil {
		return f.null(), nil
	}
	switch f.kind {
	case kindBool:
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("%s: expected a boolean, got %T", f.name, v)
		}
		return types.BoolValue(b), nil
	case kindInt:
		n, ok := v.(json.Number)
		if !ok {
			return nil, fmt.Errorf("%s: expected an integer, got %T", f.name, v)
		}
		i, err := n.Int64()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.name, err)
		}
		return types.Int64Value(i), nil
	case kindFloat:
		n, ok := v.(json.Number)
		if !ok {
			return nil, fmt.Errorf("%s: expected a number, got %T", f.name, v)
		}
		x, err := n.Float64()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.name, err)
		}
		return types.Float64Value(x), nil
	case kindStringSet:
		list, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("%s: expected an array, got %T", f.name, v)
		}
		elems := make([]attr.Value, 0, len(list))
		for _, e := range list {
			elems = append(elems, types.StringValue(scalarString(e)))
		}
		s, diags := types.SetValue(types.StringType, elems)
		if diags.HasError() {
			return nil, fmt.Errorf("%s: %v", f.name, diags)
		}
		return s, nil
	case kindObject:
		m, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: expected an object, got %T", f.name, v)
		}
		return objectFromJSON(f.children, m)
	case kindObjectList:
		list, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("%s: expected an array, got %T", f.name, v)
		}
		et := types.ObjectType{AttrTypes: attrTypes(f.children)}
		elems := make([]attr.Value, 0, len(list))
		for _, e := range list {
			m, ok := e.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%s: expected objects in the array, got %T", f.name, e)
			}
			o, err := objectFromJSON(f.children, m)
			if err != nil {
				return nil, err
			}
			elems = append(elems, o)
		}
		l, diags := types.ListValue(et, elems)
		if diags.HasError() {
			return nil, fmt.Errorf("%s: %v", f.name, diags)
		}
		return l, nil
	default:
		return types.StringValue(scalarString(v)), nil
	}
}

// scalarString renders a JSON scalar as a string: snowflakes may come back as numbers,
// and the enum-or-boolean switches as booleans.
func scalarString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bool:
		if x {
			return "on"
		}
		return "off"
	default:
		return fmt.Sprint(x)
	}
}

func objectFromJSON(fields []*field, m map[string]any) (types.Object, error) {
	vals := make(map[string]attr.Value, len(fields))
	for _, c := range fields {
		v, err := c.fromJSON(m[c.name])
		if err != nil {
			return types.Object{}, err
		}
		vals[c.tfName] = v
	}
	o, diags := types.ObjectValue(attrTypes(fields), vals)
	if diags.HasError() {
		return types.Object{}, fmt.Errorf("%v", diags)
	}
	return o, nil
}

func (f *field) null() attr.Value {
	switch f.kind {
	case kindBool:
		return types.BoolNull()
	case kindInt:
		return types.Int64Null()
	case kindFloat:
		return types.Float64Null()
	case kindStringSet:
		return types.SetNull(types.StringType)
	case kindObject:
		return types.ObjectNull(attrTypes(f.children))
	case kindObjectList:
		return types.ListNull(types.ObjectType{AttrTypes: attrTypes(f.children)})
	default:
		return types.StringNull()
	}
}

// toJSON converts a configured value to the request body's form. ok is false for a null
// or unknown value: the field isn't managed, so it's left out and Fluxer keeps its own.
func (f *field) toJSON(ctx context.Context, v attr.Value) (any, bool) {
	if v == nil || v.IsNull() || v.IsUnknown() {
		return nil, false
	}
	switch x := v.(type) {
	case types.Bool:
		return x.ValueBool(), true
	case types.Int64:
		return x.ValueInt64(), true
	case types.Float64:
		return x.ValueFloat64(), true
	case types.String:
		return x.ValueString(), true
	case types.Set:
		out := []string{}
		for _, e := range x.Elements() {
			if s, ok := e.(types.String); ok && !s.IsUnknown() && !s.IsNull() {
				out = append(out, s.ValueString())
			}
		}
		sort.Strings(out)
		return out, true
	case types.Object:
		return objectToJSON(ctx, f.children, x.Attributes()), true
	case types.List:
		out := []any{}
		for _, e := range x.Elements() {
			if o, ok := e.(types.Object); ok && !o.IsNull() && !o.IsUnknown() {
				out = append(out, objectToJSON(ctx, f.children, o.Attributes()))
			}
		}
		return out, true
	default:
		return nil, false
	}
}

func objectToJSON(ctx context.Context, fields []*field, attrs map[string]attr.Value) map[string]any {
	m := map[string]any{}
	for _, c := range fields {
		if j, ok := c.toJSON(ctx, attrs[c.tfName]); ok {
			m[c.name] = j
		}
	}
	return m
}

// keepSpelling returns got, or want where the two say the same thing differently: a
// date-time that Fluxer stores with milliseconds (2026-11-01T00:00:00.000Z for
// 2026-11-01T00:00:00Z). want is the planned value on apply and the prior state on
// refresh, so neither reports a change that isn't one.
func (f *field) keepSpelling(got, want attr.Value) attr.Value {
	if want == nil || want.IsNull() || want.IsUnknown() || got.IsNull() || got.IsUnknown() {
		return got
	}
	switch f.kind {
	case kindString:
		g, gok := got.(types.String)
		w, wok := want.(types.String)
		if gok && wok && f.dateTime && sameInstant(g.ValueString(), w.ValueString()) {
			return w
		}
	case kindObject:
		g, gok := got.(types.Object)
		w, wok := want.(types.Object)
		if !gok || !wok {
			return got
		}
		ga, wa := g.Attributes(), w.Attributes()
		out := make(map[string]attr.Value, len(ga))
		for _, c := range f.children {
			out[c.tfName] = c.keepSpelling(ga[c.tfName], wa[c.tfName])
		}
		if o, diags := types.ObjectValue(attrTypes(f.children), out); !diags.HasError() {
			return o
		}
	}
	return got
}

func sameInstant(a, b string) bool {
	ta, err1 := time.Parse(time.RFC3339Nano, a)
	tb, err2 := time.Parse(time.RFC3339Nano, b)
	return err1 == nil && err2 == nil && ta.Equal(tb)
}
