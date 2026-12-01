package provider

import (
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// serveBlocklists fakes /admin/blocklists/{list}/entries[/{value}] as Fluxer documents it:
// values stored canonically, POST and PATCH answering 204, PATCH resetting the fields it
// isn't sent to their defaults, and the list paged by value with an after cursor.
func (f *fakeFluxer) serveBlocklists(w http.ResponseWriter, r *http.Request, body map[string]any) {
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/admin/blocklists/")
	list, rest, _ := strings.Cut(rest, "/")
	def, ok := blocklists[list]
	if !ok || !strings.HasPrefix(rest, "entries") {
		f.t.Errorf("fake Fluxer: unexpected %s %s", r.Method, r.URL.Path)
		return
	}
	value, _ := url.PathUnescape(strings.TrimPrefix(strings.TrimPrefix(rest, "entries"), "/"))
	scope := r.URL.Query().Get("scope")
	if def.scoped && r.Method == http.MethodPost || def.scoped && r.Method == http.MethodPatch {
		scope, _ = body["scope"].(string)
	}
	if def.scoped != (scope != "") {
		f.write(w, 400, map[string]any{"code": "INVALID_FORM_BODY", "message": "scope"})
		return
	}
	key := list
	if scope != "" {
		key += "/" + scope
	}
	if f.blocks[key] == nil {
		f.blocks[key] = map[string]map[string]any{}
	}
	entries := f.blocks[key]
	fields := func(e map[string]any) {
		for _, k := range []string{"category", "severity", "source_url", "notes", "content_type", "match_subdomains", "reason"} {
			e[k] = nil
			if def.has(k) {
				e[k] = body[k]
			}
		}
		for k, v := range map[string]any{"category": "manual", "severity": float64(2), "match_subdomains": true} {
			if def.has(k) && e[k] == nil {
				e[k] = v
			}
		}
	}
	switch {
	case value == "" && r.Method == http.MethodPost:
		raw := body[def.valueField]
		if def.array {
			a, _ := raw.([]any)
			raw = a[0]
		}
		v, _ := raw.(string)
		stored := canonicalBlocklistValue(list, v)
		e := map[string]any{"list_type": list, "value": stored, "scope": nil, "expires_at": nil,
			"created_at": "2027-01-01T00:00:00.000Z", "created_by_user_id": "1000"}
		if scope != "" {
			e["scope"] = scope
		}
		if h, ok := body["duration_hours"].(float64); ok && h > 0 {
			e["expires_at"] = "2027-01-0" + strconv.Itoa(1+int(h)/24) + "T00:00:00.000Z"
		}
		fields(e)
		entries[stored] = e
		w.WriteHeader(204)
	case value == "" && r.Method == http.MethodGet:
		f.blockPages++
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit == 0 {
			limit = 50
		}
		after := r.URL.Query().Get("after")
		var keys []string
		for k := range entries {
			if k > after {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		more := len(keys) > limit
		if more {
			keys = keys[:limit]
		}
		items := []any{}
		for _, k := range keys {
			items = append(items, entries[k])
		}
		var next any
		if more {
			next = keys[len(keys)-1]
		}
		f.write(w, 200, map[string]any{"items": items, "has_more": more, "next_after": next})
	case value != "" && r.Method == http.MethodPatch:
		e, ok := entries[value]
		if !ok || !def.updatable {
			f.write(w, 404, map[string]any{"code": "UNKNOWN_BLOCKLIST_ENTRY"})
			return
		}
		fields(e)
		e["created_at"] = "2027-02-01T00:00:00.000Z" // Fluxer rewrites the row
		w.WriteHeader(204)
	case value != "" && r.Method == http.MethodDelete:
		if _, ok := entries[value]; !ok {
			f.write(w, 404, map[string]any{"code": "UNKNOWN_BLOCKLIST_ENTRY"})
			return
		}
		delete(entries, value)
		w.WriteHeader(204)
	default:
		f.t.Errorf("fake Fluxer: unexpected %s %s", r.Method, r.URL.Path)
	}
}

func (f *fakeFluxer) blockEntry(key, value string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.blocks[key][value]
}
