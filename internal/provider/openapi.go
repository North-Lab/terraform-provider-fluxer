package provider

import (
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"

	"github.com/North-Lab/terraform-provider-fluxer/internal/client"
)

// specDoc is the embedded admin OpenAPI document, decoded once.
type specDoc struct {
	paths   map[string]any
	schemas map[string]any
}

var loadSpec = sync.OnceValues(func() (*specDoc, error) {
	var root map[string]any
	if err := json.Unmarshal(client.AdminSpec, &root); err != nil {
		return nil, fmt.Errorf("decoding the embedded admin OpenAPI document: %w", err)
	}
	paths, _ := root["paths"].(map[string]any)
	components, _ := root["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	if paths == nil || schemas == nil {
		return nil, fmt.Errorf("the embedded admin OpenAPI document has no paths or schemas")
	}
	return &specDoc{paths: paths, schemas: schemas}, nil
})

// resolved is a schema with its references and single-entry allOf wrappers followed.
type resolved struct {
	schema   map[string]any
	nullable bool
	desc     string // the first description met on the way, the most specific one
}

func (d *specDoc) resolve(v any) resolved {
	var r resolved
	x, _ := v.(map[string]any)
	for i := 0; i < 32 && x != nil; i++ {
		if n, _ := x["nullable"].(bool); n {
			r.nullable = true
		}
		if r.desc == "" {
			r.desc, _ = x["description"].(string)
		}
		if ref, ok := x["$ref"].(string); ok {
			x, _ = d.schemas[path.Base(ref)].(map[string]any)
			continue
		}
		if all, ok := x["allOf"].([]any); ok && len(all) == 1 && x["properties"] == nil {
			x, _ = all[0].(map[string]any)
			continue
		}
		break
	}
	r.schema = x
	return r
}

// requestBody and responseBody return a JSON operation's request or 200 schema.
func (d *specDoc) requestBody(p, method string) (resolved, error) {
	return d.body(p, method, "requestBody", "content", "application/json", "schema")
}

func (d *specDoc) responseBody(p, method string) (resolved, error) {
	return d.body(p, method, "responses", "200", "content", "application/json", "schema")
}

func (d *specDoc) body(p, method string, keys ...string) (resolved, error) {
	ops, _ := d.paths[p].(map[string]any)
	v := ops[method]
	for _, k := range keys {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	if v == nil {
		return resolved{}, fmt.Errorf("the admin OpenAPI document has no %s for %s %s", keys[0], strings.ToUpper(method), p)
	}
	return d.resolve(v), nil
}

// child resolves a property of an object schema.
func (d *specDoc) child(r resolved, name string) (resolved, bool) {
	props, _ := r.schema["properties"].(map[string]any)
	v, ok := props[name]
	if !ok {
		return resolved{}, false
	}
	return d.resolve(v), true
}

type fieldKind int

const (
	kindString fieldKind = iota
	kindBool
	kindInt
	kindFloat
	kindStringSet
	kindObject
	kindObjectList
)

// field is one attribute of an instance configuration resource, built from the schema.
type field struct {
	name     string // in the JSON body
	tfName   string // the attribute's name, the same unless the section renames it
	desc     string
	kind     fieldKind
	enum     []string
	dateTime bool     // a string with format date-time
	required bool     // only inside list elements, from the schema's required list
	children []*field // kindObject and kindObjectList (the element's fields)
}

// fieldsOf builds the fields of an object schema. skip receives each field's dotted path
// (prefix + name) and drops it when true; dropped collects fields the schema has but the
// provider can't express, by path.
func (d *specDoc) fieldsOf(r resolved, prefix string, skip func(string) bool, dropped *[]string) []*field {
	props, _ := r.schema["properties"].(map[string]any)
	names := make([]string, 0, len(props))
	for n := range props {
		names = append(names, n)
	}
	sort.Strings(names)
	required := map[string]bool{}
	if req, ok := r.schema["required"].([]any); ok {
		for _, n := range req {
			if s, ok := n.(string); ok {
				required[s] = true
			}
		}
	}
	var out []*field
	for _, n := range names {
		p := prefix + n
		if skip(p) {
			continue
		}
		f, ok := d.field(n, d.resolve(props[n]), p, skip, dropped)
		if !ok {
			*dropped = append(*dropped, p)
			continue
		}
		if strings.HasPrefix(f.desc, "Deprecated") {
			continue
		}
		f.required = required[n]
		out = append(out, f)
	}
	return out
}

func (d *specDoc) field(name string, r resolved, p string, skip func(string) bool, dropped *[]string) (*field, bool) {
	r = d.pickVariant(r)
	if r.schema == nil {
		return nil, false
	}
	f := &field{name: name, tfName: name, desc: strings.TrimSpace(r.desc)}
	s := r.schema
	t, _ := s["type"].(string)
	if t == "" && s["properties"] != nil {
		t = "object"
	}
	switch t {
	case "string":
		f.kind = kindString
		f.dateTime = s["format"] == "date-time"
		if e, ok := s["enum"].([]any); ok {
			for _, v := range e {
				str, ok := v.(string)
				if !ok {
					return nil, false
				}
				f.enum = append(f.enum, str)
			}
		}
	case "boolean":
		if s["enum"] != nil {
			return nil, false // a one-way switch such as direct_messages_locked
		}
		f.kind = kindBool
	case "integer":
		f.kind = kindInt
	case "number":
		f.kind = kindFloat
	case "array":
		items := d.pickVariant(d.resolve(s["items"]))
		it, _ := items.schema["type"].(string)
		switch {
		case it == "string":
			f.kind = kindStringSet
		case it == "object" || items.schema["properties"] != nil:
			f.kind = kindObjectList
			f.children = d.fieldsOf(items, p+"[].", skip, dropped)
			if len(f.children) == 0 {
				return nil, false
			}
		default:
			return nil, false
		}
	case "object":
		f.kind = kindObject
		f.children = d.fieldsOf(r, p+".", skip, dropped)
		if len(f.children) == 0 {
			return nil, false // a free-form map
		}
	default:
		return nil, false
	}
	return f, true
}

// pickVariant reduces anyOf and oneOf to one schema: a string enum if there is one (the
// enum-or-legacy-boolean switches), else a plain string (snowflakes, string or integer),
// else the only variant.
func (d *specDoc) pickVariant(r resolved) resolved {
	var raw []any
	for _, k := range []string{"anyOf", "oneOf"} {
		if v, ok := r.schema[k].([]any); ok {
			raw = v
		}
	}
	if raw == nil {
		return r
	}
	var variants []resolved
	for _, v := range raw {
		vr := d.resolve(v)
		if t, _ := vr.schema["type"].(string); t == "null" {
			continue
		}
		variants = append(variants, vr)
	}
	pick := func(v resolved) resolved {
		if r.desc != "" {
			v.desc = r.desc
		}
		return v
	}
	for _, v := range variants {
		if t, _ := v.schema["type"].(string); t == "string" && v.schema["enum"] != nil {
			return pick(v)
		}
	}
	for _, v := range variants {
		if t, _ := v.schema["type"].(string); t == "string" {
			return pick(v)
		}
	}
	if len(variants) == 1 {
		return pick(variants[0])
	}
	return resolved{}
}
