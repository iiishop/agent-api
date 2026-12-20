package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLifecycle(t *testing.T) {
	path := t.TempDir() + "/test.db"
	const admin = "test-only-admin"
	var handler http.Handler
	now := time.Unix(1000, 0)
	start := func() func() {
		s, err := openStore(path)
		if err != nil {
			t.Fatal(err)
		}
		handler = routes(s, admin, "", func() time.Time { return now })
		return func() {
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
	stop := start()
	var expiry string
	call := func(method, url, key, body string, code int) string {
		t.Helper()
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		expiry = w.Header().Get("X-Lease-Expires-At-Ms")
		if w.Code != code || !json.Valid(w.Body.Bytes()) || strings.Contains(w.Body.String(), admin) {
			t.Fatalf("%s got %d", url, w.Code)
		}
		return strings.TrimSpace(w.Body.String())
	}
	if call("GET", "/healthz", "", "", 200) != `{"status":"ok"}` {
		t.Fatal("health")
	}
	const channels = "/admin/channels"
	const models = "/v1/models"
	const leases = "/admin/leases"
	call("GET", models, admin, "", 401)
	call("GET", models, "", "", 401)
	call("POST", channels, admin, `{"name":"a","models":["hidden","ok"]}`, 201)
	call("POST", channels, admin, `{"name":"a","models":["replace"]}`, 409)
	call("POST", channels, admin, `{"name":"b","models":["ok"]}`, 201)
	call("POST", channels, admin, `{"name":"c","models":["off"],"disabled":true}`, 201)
	call("POST", channels, admin, `{"name":"d","models":["ok"],"api_key":"private"}`, 400)
	call("POST", leases, admin, `{"issue":"X","models":[],"limit":1,"ttl":"1h"}`, 400)
	issue := func() string {
		var out struct{ Key string }
		body := call("POST", leases, admin, `{"issue":"X","models":["ok","off","missing"],"limit":1,"ttl":"1h"}`, 201)
		if json.Unmarshal([]byte(body), &out) != nil || out.Key == "" {
			t.Fatal("missing key")
		}
		return out.Key
	}
	empty := call("POST", leases, admin, `{"issue":"Y","models":["missing"],"limit":1,"ttl":"1m"}`, 201)
	var missing struct{ Key string }
	if json.Unmarshal([]byte(empty), &missing) != nil || call("GET", models, missing.Key, "", 200) != `{"object":"list","data":[]}` {
		t.Fatal("empty scope")
	}
	if expiry != "1060000" {
		t.Fatal("missing deadline for empty scope")
	}
	key := issue()
	stop()
	stop = start()
	defer stop()
	if !strings.Contains(call("GET", channels, admin, "", 200), "hidden") {
		t.Fatal("lost channel")
	}
	call("GET", channels, key, "", 401)
	call("POST", leases, key, "", 401)
	if call("GET", models, key, "", 200) != `{"object":"list","data":[{"id":"ok","object":"model"}]}` {
		t.Fatal("scope")
	}
	if expiry != "4600000" {
		t.Fatal("missing deadline after restart")
	}
	revoke := `{"key":"` + key + `"}`
	call("POST", leases+"/revoke", key, revoke, 401)
	call("POST", leases+"/revoke", admin, revoke, 200)
	call("GET", models, key, "", 401)
	key = issue()
	now = now.Add(time.Hour)
	call("GET", models, key, "", 401)
	if expiry != "" {
		t.Fatal("deadline disclosed after expiry")
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), key) {
		t.Fatal("storage")
	}
}

func TestStatic(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/index.html", []byte("shell"), 0600); err != nil {
		t.Fatal(err)
	}
	h := routes(nil, "private", dir, time.Now)
	for path, status := range map[string]int{"/": 200, "/admin/channels": 401, "/healthz": 200, "/.env": 404} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != status || (path == "/" && w.Body.String() != "shell") {
			t.Fatal(path, w.Code)
		}
	}
}
