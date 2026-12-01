package provider

import (
	"net/http"
	"sort"
)

// fakeLimitDefaults are the built-in rules' default limits (a few of Fluxer's keys).
var fakeLimitDefaults = map[string]map[string]any{
	"default":          {"max_guilds": float64(200), "max_bookmarks": float64(300), "max_guild_members": float64(1000000), "feature_guild_create": float64(0)},
	"very_large_guild": {"max_guild_members": float64(10000000)},
}

var fakeLimitFilters = map[string]any{
	"very_large_guild": map[string]any{"guildFeatures": []any{"VERY_LARGE_GUILD"}},
}

// mergeLimits applies a PUT as Fluxer does: built-in rules and keys left out come back
// with their defaults, custom rules are kept as sent and the rest dropped.
func mergeLimits(doc map[string]any) map[string]any {
	traits, _ := doc["traitDefinitions"].([]any)
	if traits == nil {
		traits = []any{}
	}
	sent := map[string]map[string]any{}
	rules, _ := doc["rules"].([]any)
	for _, r := range rules {
		m, _ := r.(map[string]any)
		id, _ := m["id"].(string)
		sent[id] = m
	}
	var ids []string
	for id := range sent {
		ids = append(ids, id)
	}
	for id := range fakeLimitDefaults {
		if sent[id] == nil {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	out := []any{}
	for _, id := range ids {
		limits := map[string]any{}
		for k, v := range fakeLimitDefaults[id] {
			limits[k] = v
		}
		rule := map[string]any{"id": id}
		if f, ok := fakeLimitFilters[id]; ok {
			rule["filters"] = f
		}
		if s := sent[id]; s != nil {
			if l, ok := s["limits"].(map[string]any); ok {
				for k, v := range l {
					limits[k] = v
				}
			}
			if f, ok := s["filters"]; ok {
				rule["filters"] = f
			}
		}
		rule["limits"] = limits
		out = append(out, rule)
	}
	return map[string]any{"traitDefinitions": traits, "rules": out}
}

func (f *fakeFluxer) serveLimitConfig(w http.ResponseWriter, r *http.Request, body map[string]any) {
	if f.limits == nil {
		f.limits = mergeLimits(map[string]any{})
	}
	if r.Method == http.MethodPut {
		lc, _ := body["limit_config"].(map[string]any)
		f.limits = mergeLimits(lc)
	}
	f.write(w, 200, map[string]any{"limit_config": f.limits, "defaults": fakeLimitDefaults, "self_hosted": true})
}

// limitRule returns a stored rule by ID, or nil.
func (f *fakeFluxer) limitRule(id string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	rules, _ := f.limits["rules"].([]any)
	for _, r := range rules {
		if m, _ := r.(map[string]any); m["id"] == id {
			return m
		}
	}
	return nil
}
