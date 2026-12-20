package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAdminChannelDeleteWithUsage(t *testing.T) {
	h, key := gateway(t, "openai", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[],"usage":{"prompt_tokens":2,"completion_tokens":1}}`)
	})
	invoke(t, h, chatPath, key, prompt, 200)
	logs := invoke(t, h, "/admin/usage?group=logs", "admin", "", 200)
	if !strings.Contains(logs, `"channel":"a"`) || !strings.Contains(logs, `"total_tokens":3`) {
		t.Fatal("missing initial usage")
	}
	const name = `{"name":"a"}`
	invoke(t, h, "/admin/channels/delete", key, name, 401)
	invoke(t, h, "/admin/channels/delete", "admin", name, 200)
	if strings.TrimSpace(invoke(t, h, "/admin/channels", "admin", "", 200)) != "[]" || !strings.Contains(invoke(t, h, "/v1/models", key, "", 200), `"data":[]`) {
		t.Fatal("deleted channel visible")
	}
	for _, action := range []string{"enable", "disable", "probe", "delete", "update"} {
		invoke(t, h, "/admin/channels/"+action, "admin", name, 404)
	}
	invoke(t, h, chatPath, key, prompt, 403)
	if invoke(t, h, "/admin/usage?group=logs", "admin", "", 200) != logs {
		t.Fatal("usage changed")
	}
	invoke(t, h, "/admin/channels", "admin", `{"name":"a","models":["m"],"base_url":"http://localhost:1","quota":3}`, 201)
	invoke(t, h, chatPath, key, prompt, 429)
}

func TestAdminSettings(t *testing.T) {
	h, key := gateway(t, "openai", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"choices":[]}`) })
	const path = "/admin/settings"
	invoke(t, h, path, key, "", 401)
	invoke(t, h, path, key, `{"global_limit":0}`, 401)
	for i, v := range []string{"null", "19", "0", "null"} {
		body := `{"global_limit":` + v + `}`
		if i != 0 {
			invoke(t, h, path, "admin", body, 200)
		}
		for _, bad := range []string{`{}`, `{"global_limit":-1}`, `{"global_limit":1.2}`} {
			invoke(t, h, path, "admin", bad, 400)
		}
		if strings.TrimSpace(invoke(t, h, path, "admin", "", 200)) != body {
			t.Fatal("wrong limit")
		}
		if v == "0" {
			invoke(t, h, chatPath, key, prompt, 429)
		}
	}
	invoke(t, h, chatPath, key, prompt, 200)
}

func TestAdminChannelUpdate(t *testing.T) {
	h, key := gateway(t, "openai", func(w http.ResponseWriter, r *http.Request) {
		if bearer(r) != secret {
			t.Error("lost upstream key")
		}
		fmt.Fprint(w, `{"choices":[]}`)
	})
	const path = "/admin/channels/update"
	const patch = `{"name":"a","models":["off"],"quota":0,"api_key":""}`
	invoke(t, h, path, key, patch, 401)
	invoke(t, h, "/admin/channels/disable", "admin", `{"name":"a"}`, 200)
	body := invoke(t, h, path, "admin", patch, 200)
	for _, part := range []string{`"disabled":true`, `"has_api_key":true`, `"quota":0`, `"models":["off"]`} {
		if !strings.Contains(body, part) {
			t.Fatal("missing " + part)
		}
	}
	for _, bad := range []string{`{"name":"a","models":[]}`, `{"name":"a","quota":-1}`, `{"name":"a","base_url":"https://example.org"}`, `{"name":"a","type":"invalid"}`} {
		invoke(t, h, path, "admin", bad, 400)
	}
	invoke(t, h, "/admin/channels/enable", "admin", `{"name":"a"}`, 200)
	invoke(t, h, chatPath, key, prompt, 403)
	body = invoke(t, h, path, "admin", `{"name":"a","models":["m"],"quota":null}`, 200)
	if strings.Contains(body, "quota") {
		t.Fatal("quota not cleared")
	}
	invoke(t, h, chatPath, key, prompt, 200)
	body = invoke(t, h, path, "admin", `{"name":"a","base_url":"http://localhost:1","type":"ollama","api_key":null}`, 200)
	if !strings.Contains(body, `"has_api_key":false`) || !strings.Contains(body, `"type":"ollama"`) {
		t.Fatal("credential not cleared")
	}
}

func TestAdminLoopErrors(t *testing.T) {
	h, key := gateway(t, "openai", nil)
	for _, path := range []string{"/admin/channels", "/admin/channels/update"} {
		for _, tc := range []struct{ url, key, code string }{
			{"http://localhost:8080/v1", "", "self_url"},
			{"http://localhost:99999", "", "invalid_url"},
			{"http://localhost:1", "admin", "self_key"},
			{"http://localhost:1", key, "self_key"},
		} {
			body := fmt.Sprintf(`{"name":"a","models":["m"],"base_url":%q,"api_key":%q}`, tc.url, tc.key)
			got := invoke(t, h, path, "admin", body, 400)
			if strings.TrimSpace(got) != `{"error":"`+tc.code+`"}` {
				t.Errorf("%s missing %s", path, tc.code)
			}
		}
	}
}

func TestAdminUpgradeV2(t *testing.T) {
	path := t.TempDir() + "/db"
	db, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	// Reconstruct v2 by removing the sole v3 column.
	_, err = db.Exec(`ALTER TABLE channels DROP COLUMN deleted;
 PRAGMA user_version=2;
 INSERT INTO channels(name,models,api_key) VALUES('legacy','["m"]','synthetic');
 UPDATE settings SET global_limit=0;`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, err = openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := routes(db, "admin", "", time.Now)
	if !strings.Contains(invoke(t, h, "/admin/channels", "admin", "", 200), `"has_api_key":true`) || !strings.Contains(invoke(t, h, "/admin/settings", "admin", "", 200), `"global_limit":0`) {
		t.Fatal("migration lost settings or channel")
	}
	invoke(t, h, "/admin/channels/delete", "admin", `{"name":"legacy"}`, 200)
	var erased bool
	if err := db.QueryRow("SELECT disabled AND deleted AND api_key='' FROM channels WHERE name='legacy'").Scan(&erased); err != nil || !erased {
		t.Fatal("deleted channel retained credentials")
	}
}
