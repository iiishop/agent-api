package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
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
	const name = `{"name":"a","revision":1}`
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
			invoke(t, h, path, "admin", strings.Replace(bad, "{", `{"revision":2,`, 1), 400)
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
	const patch = `{"name":"a","revision":1,"models":["off"],"quota":0,"api_key":""}`
	invoke(t, h, path, key, patch, 401)
	invoke(t, h, "/admin/channels/disable", "admin", `{"name":"a"}`, 200)
	body := invoke(t, h, path, "admin", patch, 200)
	for _, part := range []string{`"disabled":true`, `"has_api_key":true`, `"quota":0`, `"models":["off"]`} {
		if !strings.Contains(body, part) {
			t.Fatal("missing " + part)
		}
	}
	for _, bad := range []string{`{"name":"a","models":[]}`, `{"name":"a","quota":-1}`, `{"name":"a","base_url":"https://example.org"}`, `{"name":"a","type":"invalid"}`} {
		invoke(t, h, path, "admin", strings.Replace(bad, "{", `{"revision":2,`, 1), 400)
	}
	invoke(t, h, "/admin/channels/enable", "admin", `{"name":"a"}`, 200)
	invoke(t, h, chatPath, key, prompt, 403)
	body = invoke(t, h, path, "admin", `{"name":"a","revision":2,"models":["m"],"quota":null}`, 200)
	if strings.Contains(body, "quota") {
		t.Fatal("quota not cleared")
	}
	invoke(t, h, chatPath, key, prompt, 200)
	body = invoke(t, h, path, "admin", `{"name":"a","revision":3,"base_url":"http://localhost:1","type":"ollama","api_key":null}`, 200)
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
			if strings.HasSuffix(path, "/update") {
				body = strings.Replace(body, "{", `{"revision":1,`, 1)
			}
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
	// Reconstruct v2 by removing later columns.
	_, err = db.Exec(`ALTER TABLE leases DROP COLUMN revoked_at;
 ALTER TABLE channels DROP COLUMN revision;
 ALTER TABLE channels DROP COLUMN deleted;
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
	invoke(t, h, "/admin/channels/delete", "admin", `{"name":"legacy","revision":1}`, 200)
	var erased bool
	if err := db.QueryRow("SELECT disabled AND deleted AND api_key='' FROM channels WHERE name='legacy'").Scan(&erased); err != nil || !erased {
		t.Fatal("deleted channel retained credentials")
	}
}

func TestChannelRevision(t *testing.T) {
	h, _ := gateway(t, "openai", func(http.ResponseWriter, *http.Request) {})
	const path = "/admin/channels"
	const name = `{"name":"a","revision":1}`
	check := func(body string, revision int) {
		t.Helper()
		if !strings.Contains(body, fmt.Sprintf(`"revision":%d`, revision)) {
			t.Fatalf("expected channel revision %d", revision)
		}
	}
	check(invoke(t, h, path, "admin", "", 200), 1)
	invoke(t, h, path+"/disable", "admin", name, 200)
	check(invoke(t, h, path, "admin", "", 200), 1)
	check(invoke(t, h, path+"/update", "admin", name, 200), 2)
	invoke(t, h, path+"/delete", "admin", `{"name":"a","revision":2}`, 200)
	check(invoke(t, h, path, "admin", `{"name":"a","models":["m"],"base_url":"http://localhost:1"}`, 201), 3)
	check(invoke(t, h, path, "admin", "", 200), 3)
}

func TestUpgradeV3ChannelRevision(t *testing.T) {
	path := t.TempDir() + "/db"
	db, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`ALTER TABLE leases DROP COLUMN revoked_at;
 ALTER TABLE channels DROP COLUMN revision;
 PRAGMA user_version=3;
 INSERT INTO channels(name,models,disabled,deleted) VALUES('live','["m"]',0,0),('gone','[]',1,1);`)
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
	body := invoke(t, h, "/admin/channels", "admin", "", 200)
	if !strings.Contains(body, `"revision":1`) || !strings.Contains(body, `"name":"live"`) || strings.Contains(body, "gone") {
		t.Fatal("incorrect migrated channel list")
	}
	if !strings.Contains(invoke(t, h, "/admin/channels", "admin", `{"name":"gone","models":["m"],"base_url":"http://localhost:1"}`, 201), `"revision":2`) {
		t.Fatal("missing reimport revision")
	}
}

func TestStaleChannelActions(t *testing.T) {
	const path = "/admin/channels"
	for _, action := range []string{"update", "delete", "enable", "disable", "probe"} {
		t.Run(action, func(t *testing.T) {
			var hits atomic.Int32
			h, _ := gateway(t, "openai", func(w http.ResponseWriter, r *http.Request) { hits.Add(1) })
			var original []channelInfo
			if err := json.Unmarshal([]byte(invoke(t, h, path, "admin", "", 200)), &original); err != nil {
				t.Fatal(err)
			}
			const old = `{"name":"a","revision":1}`
			invoke(t, h, path+"/delete", "admin", old, 200)
			invoke(t, h, path+"/"+action, "admin", old, 404)
			body := fmt.Sprintf(`{"name":"a","base_url":%q,"models":["m","hidden"],"disabled":%t}`, original[0].BaseURL, action == "enable")
			invoke(t, h, path, "admin", body, 201)
			before := invoke(t, h, path, "admin", "", 200)
			stale := old
			if action == "update" {
				stale = `{"name":"a","revision":1,"models":["wrong"]}`
			}
			got := invoke(t, h, path+"/"+action, "admin", stale, 409)
			if strings.TrimSpace(got) != `{"error":"channel_changed"}` || hits.Load() != 0 || before != invoke(t, h, path, "admin", "", 200) {
				t.Fatal("stale action changed channel, probed upstream or returned wrong conflict")
			}
			invoke(t, h, path+"/"+action, "admin", `{"name":"a","revision":2}`, 200)
			if action == "probe" && hits.Load() != 1 {
				t.Fatal("expected one fresh probe")
			}
		})
	}
}

func TestChannelActionRevisionInput(t *testing.T) {
	for _, action := range []string{"update", "delete", "enable", "disable", "probe"} {
		t.Run(action, func(t *testing.T) {
			h, _ := gateway(t, "openai", func(http.ResponseWriter, *http.Request) {})
			path := "/admin/channels/" + action
			for _, bad := range []string{"null", "0", "-1", "1.5", `"1"`, "true", "9223372036854775808"} {
				invoke(t, h, path, "admin", `{"name":"a","revision":`+bad+"}", 400)
			}
			status := 200
			if action == "update" || action == "delete" {
				status = 400
			}
			invoke(t, h, path, "admin", `{"name":"a"}`, status)
		})
	}
}
