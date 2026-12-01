package provider

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

// serveAPIKeys fakes /admin/api-keys: the key is returned only on create, PATCH renames
// or replaces the ACLs, DELETE revokes.
func (f *fakeFluxer) serveAPIKeys(w http.ResponseWriter, r *http.Request, body map[string]any) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/admin/api-keys"), "/")
	switch {
	case id == "" && r.Method == http.MethodPost:
		f.nextID++
		id = fmt.Sprintf("key%d", f.nextID)
		var expires any
		if d, ok := body["expires_in_days"].(float64); ok {
			expires = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(d)).Format("2006-01-02T15:04:05.000Z")
		}
		k := map[string]any{
			"key_id": id, "name": body["name"], "acls": body["acls"], "expires_at": expires,
			"created_at": "2027-01-01T00:00:00.000Z", "last_used_at": nil, "created_by_user_id": "1000",
		}
		f.apiKeys[id] = k
		out := map[string]any{"key": "fluxer-admin-secret-" + id}
		for kk, v := range k {
			if kk != "last_used_at" && kk != "created_by_user_id" { // as Fluxer's create response
				out[kk] = v
			}
		}
		f.write(w, 200, out)
	case id != "":
		k, ok := f.apiKeys[id]
		if !ok {
			f.write(w, 404, map[string]any{"code": "UNKNOWN_API_KEY"})
			return
		}
		switch r.Method {
		case http.MethodGet:
			f.write(w, 200, k)
		case http.MethodPatch:
			for _, field := range []string{"name", "acls"} {
				if v, ok := body[field]; ok {
					k[field] = v
				}
			}
			f.write(w, 200, k)
		case http.MethodDelete:
			delete(f.apiKeys, id)
			f.write(w, 200, map[string]any{"success": true})
		}
	default:
		f.t.Errorf("fake Fluxer: unexpected %s %s", r.Method, r.URL.Path)
	}
}

// serveRegistrationURLs fakes /admin/instance/registration-urls; the links live in the
// instance configuration's registration.urls. DELETE revokes, a second DELETE removes.
func (f *fakeFluxer) serveRegistrationURLs(w http.ResponseWriter, r *http.Request, body map[string]any) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/admin/instance/registration-urls"), "/")
	reg, _ := f.config["registration"].(map[string]any)
	urls, _ := reg["urls"].([]any)
	find := func() (int, map[string]any) {
		for i, u := range urls {
			if m, _ := u.(map[string]any); m["id"] == id {
				return i, m
			}
		}
		return -1, nil
	}
	switch {
	case id == "" && r.Method == http.MethodPost:
		f.nextID++
		id = fmt.Sprintf("reg%d", f.nextID)
		approval, _ := body["approval_required"].(bool)
		u := map[string]any{
			"id": id, "label": body["label"], "created_by_user_id": "1000",
			"created_at": "2027-01-01T00:00:00.000Z", "expires_at": nil, "max_uses": body["max_uses"],
			"use_count": 0, "revoked_at": nil, "approval_required": approval, "last_used_at": nil,
			"last_used_by_user_id": nil, "invite_code": body["invite_code"],
		}
		if ts, ok := body["expires_at"].(string); ok {
			t, err := time.Parse(time.RFC3339Nano, ts)
			if err != nil {
				f.write(w, 400, map[string]any{"code": "INVALID_FORM_BODY"})
				return
			}
			u["expires_at"] = t.UTC().Format("2006-01-02T15:04:05.000Z")
		}
		reg["urls"] = append(urls, u)
		code := "code-" + id
		f.write(w, 200, map[string]any{"registration_url": u, "code": code, "url": "https://chat.example.com/register/" + code})
	case id != "" && r.Method == http.MethodPatch:
		_, u := find()
		if u == nil {
			f.write(w, 404, map[string]any{"code": "UNKNOWN_REGISTRATION_URL"})
			return
		}
		u["label"] = body["label"]
		if body["label"] == "" {
			u["label"] = nil
		}
		f.write(w, 200, f.config)
	case id != "" && r.Method == http.MethodDelete:
		i, u := find()
		if u == nil {
			f.write(w, 404, map[string]any{"code": "UNKNOWN_REGISTRATION_URL"})
			return
		}
		f.regURLDels[id]++
		if u["revoked_at"] == nil {
			u["revoked_at"] = "2027-01-02T00:00:00.000Z"
		} else {
			reg["urls"] = append(urls[:i:i], urls[i+1:]...)
		}
		f.write(w, 200, f.config)
	default:
		f.t.Errorf("fake Fluxer: unexpected %s %s", r.Method, r.URL.Path)
	}
}

func (f *fakeFluxer) apiKey(id string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.apiKeys[id]
}

// registrationURL returns a link by ID, or nil.
func (f *fakeFluxer) registrationURL(id string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.registrationURLUnlocked(id)
}

func (f *fakeFluxer) registrationURLUnlocked(id string) map[string]any {
	reg, _ := f.config["registration"].(map[string]any)
	urls, _ := reg["urls"].([]any)
	for _, u := range urls {
		if m, _ := u.(map[string]any); m["id"] == id {
			return m
		}
	}
	return nil
}

// registrationURLCount is how many links Fluxer lists, revoked ones included.
func (f *fakeFluxer) registrationURLCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	reg, _ := f.config["registration"].(map[string]any)
	urls, _ := reg["urls"].([]any)
	return len(urls)
}

func (f *fakeFluxer) withLock(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

// serveUsers fakes /admin/acls, GET /admin/users/{id|@me} and PUT /admin/users/{id}/acls.
func (f *fakeFluxer) serveUsers(w http.ResponseWriter, r *http.Request, body map[string]any) {
	if r.URL.Path == "/admin/acls" {
		acls := []any{}
		for _, a := range adminACLs() {
			acls = append(acls, a)
		}
		f.write(w, 200, map[string]any{"acls": acls})
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/admin/users/"), "/")
	id := parts[0]
	if id == "@me" {
		f.write(w, 200, map[string]any{"user": f.users["1000"], "pending_registration_count": nil})
		return
	}
	u, ok := f.users[id]
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		if !ok {
			f.write(w, 404, map[string]any{"code": "UNKNOWN_USER"})
			return
		}
		f.write(w, 200, map[string]any{"users": []any{u}})
	case len(parts) == 2 && parts[1] == "acls" && r.Method == http.MethodPut:
		if !ok {
			f.write(w, 404, map[string]any{"code": "UNKNOWN_USER"})
			return
		}
		u["acls"] = body["acls"]
		f.write(w, 200, map[string]any{"user": u})
	default:
		f.t.Errorf("fake Fluxer: unexpected %s %s", r.Method, r.URL.Path)
	}
}
