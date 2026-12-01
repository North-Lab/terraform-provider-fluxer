package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeFluxer is an in-memory stand-in for Fluxer's admin voice API with the same quirks
// as the real one: responses wrapped in {"region": ...} or {"server": ...}, a missing
// object answered with 200 and null, and the API secret accepted but never returned.
type fakeFluxer struct {
	t       *testing.T
	key     string
	mu      sync.Mutex
	regions map[string]map[string]any
	servers map[string]map[string]any // "<region>/<server>"
	secrets map[string]string         // "<region>/<server>" -> last api_secret received

	config        map[string]any    // the instance configuration document
	configSecrets map[string]string // dotted path -> last secret received there
	patches       []map[string]any  // instance configuration PATCH bodies, in order

	apiKeys    map[string]map[string]any // key_id -> key, as GET shows it
	nextID     int
	regURLDels map[string]int // registration URL id -> DELETE calls
	users      map[string]map[string]any
	blocks     map[string]map[string]map[string]any // list (or list/scope) -> stored value -> entry
	blockPages int                                  // list pages served
	limits     map[string]any                       // the stored limit configuration
}

// configSecretFlags maps each secret in the instance configuration to the flag GET shows
// instead, as Fluxer does.
var configSecretFlags = map[string]string{
	"sso.client_secret":                "sso.client_secret_set",
	"integrations.email.smtp.password": "integrations.email.smtp.password_set",
	"integrations.gif.klipy_api_key":   "integrations.gif.klipy_api_key_set",
	"integrations.youtube.api_key":     "integrations.youtube.api_key_set",
	"billing.stripe_secret_key":        "billing.stripe_secret_key_set",
	"billing.stripe_webhook_secret":    "billing.stripe_webhook_secret_set",
}

// seedConfig is a starting configuration: a little of each section the tests touch,
// including values a configuration never sets, which must survive a PATCH.
func seedConfig() map[string]any {
	return map[string]any{
		"sso": map[string]any{
			"enabled": false, "enforced": false, "display_name": "Pocket ID", "button_label": nil,
			"issuer": nil, "client_id": nil, "client_secret_set": false, "scope": nil,
			"redirect_uri":    "https://chat.example.com/api/v1/sso/callback",
			"allowed_domains": []any{}, "auto_provision": true, "group_role_mappings": []any{},
		},
		"notice":  nil, // no notice: Fluxer sends null, not an object
		"captcha": map[string]any{"provider": "altcha", "cost": 5000, "max_counter": 1000000},
		"media": map[string]any{
			"attachment_decay": map[string]any{
				"enabled": nil, "min_size_mb": 5, "max_size_mb": 500, "min_lifetime_days": 14,
				"max_lifetime_days": 365, "curve": 0.5,
				"effective": map[string]any{"enabled": true},
			},
			"proxy_attachments_through_api": false,
		},
		"integrations": map[string]any{
			"email": map[string]any{
				"delivery": nil, "from_email": nil, "from_name": nil, "effective_delivery": "off",
				"smtp": map[string]any{"host": nil, "port": 587, "username": nil, "password_set": false, "tls_mode": "starttls"},
			},
			"gif": map[string]any{"klipy_api_key_set": false, "effective_available": false},
		},
		"registration": map[string]any{
			"mode": "closed", "admin_registration_urls_enabled": true, "allowed_email_domains": []any{},
			"urls": []any{},
		},
		"warnings": []any{},
	}
}

// mergeConfig merges a PATCH body into the document the way Fluxer does: objects field by
// field, anything else replaced, null clearing, and secrets swapped for their flags.
func (f *fakeFluxer) mergeConfig(dst, src map[string]any, prefix string) {
	for k, v := range src {
		p := prefix + k
		if flag, ok := configSecretFlags[p]; ok {
			s, _ := v.(string)
			f.configSecrets[p] = s
			setDotted(f.config, flag, s != "")
			continue
		}
		if sm, ok := v.(map[string]any); ok {
			dm, ok := dst[k].(map[string]any)
			if !ok {
				dm = map[string]any{}
				dst[k] = dm
			}
			f.mergeConfig(dm, sm, p+".")
			continue
		}
		dst[k] = v
	}
}

func newFakeFluxer(t *testing.T) (*fakeFluxer, *httptest.Server) {
	f := &fakeFluxer{
		t: t, key: "test-admin-key",
		regions: map[string]map[string]any{},
		servers: map[string]map[string]any{},
		secrets: map[string]string{},

		config:        seedConfig(),
		configSecrets: map[string]string{},
		apiKeys:       map[string]map[string]any{},
		regURLDels:    map[string]int{},
		blocks:        map[string]map[string]map[string]any{},
		users: map[string]map[string]any{
			"1000": {"id": "1000", "username": "admin", "global_name": nil, "bot": false, "system": false,
				"acls": []any{"*"}, "traits": []any{"passkey"}, "email": "admin@example.com", "last_active_ip": "192.0.2.1"},
			"2000": {"id": "2000", "username": "mod", "global_name": "Moderator", "bot": false, "system": false,
				"acls": []any{}, "traits": []any{}, "email": "mod@example.com", "last_active_ip": "192.0.2.2"},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeFluxer) write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

var regionDefaults = map[string]any{
	"is_default": false, "hidden": false, "vip_only": false,
	"required_guild_features": []any{}, "allowed_guild_ids": []any{}, "allowed_user_ids": []any{},
}

var serverDefaults = map[string]any{
	"latitude": nil, "longitude": nil, "is_active": true, "draining": false,
	"soft_connection_limit": nil, "notes": nil, "internal_endpoint": nil,
	"public_ipv4": nil, "public_ipv6": nil, "vip_only": false,
	"required_guild_features": []any{}, "allowed_guild_ids": []any{}, "allowed_user_ids": []any{},
}

// merge applies a request body to an object, keeping the API secret out of it.
func merge(obj, body map[string]any, secretSink func(string)) {
	for k, v := range body {
		if k == "api_secret" {
			if s, ok := v.(string); ok {
				secretSink(s)
			}
			continue
		}
		obj[k] = v
	}
}

func (f *fakeFluxer) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Admin "+f.key {
		f.write(w, 401, map[string]any{"code": "UNAUTHORIZED", "message": "Unauthorized."})
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	var body map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	if r.URL.Path == "/admin/instance/config" {
		switch r.Method {
		case http.MethodGet:
			f.write(w, 200, f.config)
		case http.MethodPatch:
			f.patches = append(f.patches, body)
			f.mergeConfig(f.config, body, "")
			// As Fluxer does: an empty message removes the notice, and times are stored
			// with milliseconds.
			if n, ok := f.config["notice"].(map[string]any); ok {
				if m, _ := n["message"].(string); m == "" {
					f.config["notice"] = nil
				} else {
					for _, k := range []string{"starts_at", "ends_at"} {
						if ts, ok := n[k].(string); ok {
							if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
								n[k] = t.UTC().Format("2006-01-02T15:04:05.000Z")
							}
						}
					}
				}
			}
			f.write(w, 200, f.config)
		default:
			f.t.Errorf("fake Fluxer: unexpected %s %s", r.Method, r.URL.Path)
		}
		return
	}
	if r.URL.Path == "/admin/acls" || strings.HasPrefix(r.URL.Path, "/admin/users/") {
		f.serveUsers(w, r, body)
		return
	}
	if r.URL.Path == "/admin/limit-config" {
		f.serveLimitConfig(w, r, body)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/admin/blocklists/") {
		f.serveBlocklists(w, r, body)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/admin/api-keys") {
		f.serveAPIKeys(w, r, body)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/admin/instance/registration-urls") {
		f.serveRegistrationURLs(w, r, body)
		return
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/admin/voice/regions"), "/"), "/")
	copyMap := func(m map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range m {
			out[k] = v
		}
		return out
	}

	switch {
	case len(parts) == 1 && parts[0] == "" && r.Method == http.MethodPost: // create region
		id, _ := body["id"].(string)
		if _, exists := f.regions[id]; exists {
			f.write(w, 400, map[string]any{"code": "VOICE_REGION_EXISTS"})
			return
		}
		obj := copyMap(regionDefaults)
		merge(obj, body, func(string) {})
		f.regions[id] = obj
		f.write(w, 200, map[string]any{"region": obj})

	case len(parts) == 1 && parts[0] != "": // one region
		id := parts[0]
		obj, ok := f.regions[id]
		switch r.Method {
		case http.MethodGet:
			if !ok {
				f.write(w, 200, map[string]any{"region": nil})
				return
			}
			f.write(w, 200, map[string]any{"region": obj})
		case http.MethodPatch:
			if !ok {
				f.write(w, 404, map[string]any{"code": "UNKNOWN_VOICE_REGION"})
				return
			}
			merge(obj, body, func(string) {})
			f.write(w, 200, map[string]any{"region": obj})
		case http.MethodDelete:
			delete(f.regions, id)
			f.write(w, 200, map[string]any{"success": true})
		}

	case len(parts) == 2 && parts[1] == "servers" && r.Method == http.MethodPost: // create server
		region := parts[0]
		if _, ok := f.regions[region]; !ok {
			f.write(w, 404, map[string]any{"code": "UNKNOWN_VOICE_REGION"})
			return
		}
		id, _ := body["server_id"].(string)
		k := region + "/" + id
		obj := copyMap(serverDefaults)
		obj["region_id"] = region
		merge(obj, body, func(s string) { f.secrets[k] = s })
		delete(obj, "api_key") // not returned either
		f.servers[k] = obj
		f.write(w, 200, map[string]any{"server": obj})

	case len(parts) == 3 && parts[1] == "servers": // one server
		k := parts[0] + "/" + parts[2]
		obj, ok := f.servers[k]
		switch r.Method {
		case http.MethodGet:
			if !ok {
				f.write(w, 200, map[string]any{"server": nil})
				return
			}
			f.write(w, 200, map[string]any{"server": obj})
		case http.MethodPatch:
			if !ok {
				f.write(w, 404, map[string]any{"code": "UNKNOWN_VOICE_SERVER"})
				return
			}
			merge(obj, body, func(s string) { f.secrets[k] = s })
			delete(obj, "api_key")
			f.write(w, 200, map[string]any{"server": obj})
		case http.MethodDelete:
			delete(f.servers, k)
			f.write(w, 200, map[string]any{"success": true})
		}

	default:
		f.t.Errorf("fake Fluxer: unexpected %s %s", r.Method, r.URL.Path)
		f.write(w, 404, map[string]any{"code": "NOT_FOUND"})
	}
}

// set changes a field behind the provider's back, as an edit in the admin panel would.
func (f *fakeFluxer) set(kind, key, field string, value any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if kind == "region" {
		f.regions[key][field] = value
	} else {
		f.servers[key][field] = value
	}
}

func (f *fakeFluxer) remove(kind, key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if kind == "region" {
		delete(f.regions, key)
	} else {
		delete(f.servers, key)
	}
}

func (f *fakeFluxer) secret(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.secrets[key]
}

func (f *fakeFluxer) get(kind, key, field string) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if kind == "region" {
		return f.regions[key][field]
	}
	return f.servers[key][field]
}

// configValue returns a value of the instance configuration by dotted path.
func (f *fakeFluxer) configValue(dotted string) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return getDotted(f.config, dotted)
}

// setConfig changes the instance configuration behind the provider's back.
func (f *fakeFluxer) setConfig(dotted string, v any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	setDotted(f.config, dotted, v)
}

func (f *fakeFluxer) configSecret(dotted string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.configSecrets[dotted]
}

// lastPatch returns the last instance configuration PATCH body.
func (f *fakeFluxer) lastPatch() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.patches) == 0 {
		return nil
	}
	return f.patches[len(f.patches)-1]
}
