package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const auditPath = "/admin/audit"

func TestAuditSnapshot(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/messages") {
			fmt.Fprint(w, `{"id":"a","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4}}`)
		} else {
			fmt.Fprint(w, `{"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":2}}}`)
		}
	}))
	defer s.Close()
	db, err := openStore(t.TempDir() + "/db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 12, 20, 7, 59, 59, 0, time.FixedZone("local", 8*3600))
	h := routes(db, "admin", "", func() time.Time { return now })
	for model, kind := range map[string]string{"m": "openai", "n": "anthropic"} {
		invoke(t, h, "/admin/channels", "admin", fmt.Sprintf(`{"name":%q,"models":[%q],"type":%q,"base_url":%q,"api_key":%q}`, model, model, kind, s.URL, secret), 201)
	}
	issue := func() leaseView {
		var l leaseView
		if json.Unmarshal([]byte(invoke(t, h, "/admin/leases", "admin", `{"name":"same","purpose":"audit","quota":100}`, 201)), &l) != nil {
			t.Fatal("issue")
		}
		return l
	}
	a, b := issue(), issue()
	invoke(t, h, chatPath, a.Key, prompt, 200)
	now = now.Add(time.Second)
	invoke(t, h, chatPath, a.Key, prompt, 200)
	invoke(t, h, chatPath, a.Key, strings.Replace(prompt, `"m"`, `"n"`, 1), 200)
	invoke(t, h, chatPath, b.Key, prompt, 200)
	revoked := now.Unix()
	for range 2 {
		invoke(t, h, "/admin/leases/revoke", "admin", fmt.Sprintf(`{"id":%q}`, a.ID), 200)
		now = now.Add(time.Second)
	}
	invoke(t, h, chatPath, a.Key, prompt, 401)
	if data := invoke(t, h, "/admin/usage?group=day&key_id="+a.ID, "admin", "", 200); !strings.Contains(data, `"total_tokens":22`) || !strings.Contains(data, `"day":"2026-12-19"`) {
		t.Fatal(data)
	}
	invoke(t, h, auditPath, b.Key, "", 401)
	type contribution struct {
		meter
		ID          string `json:"key_id"`
		Name, Model string
	}
	type day struct {
		meter
		Day          string
		Keys, Models []contribution
	}
	read := func(query string) {
		raw := invoke(t, h, auditPath+query, "admin", "", 200)
		if strings.Contains(raw, "lease_") || strings.Contains(raw, `"key":`) || strings.Contains(raw, "sealed") || strings.Contains(raw, "key_hash") {
			t.Fatal("credential field in audit")
		}
		var report struct {
			TodayUsage meter `json:"today_usage"`
			Today      string
			Total      meter
			Days       []day
			Models     []contribution
			KeyInfo    *struct {
				leaseView
				Revoked int64 `json:"revoked_at"`
			} `json:"lease"`
		}
		if err := json.Unmarshal([]byte(raw), &report); err != nil {
			t.Fatal(err)
		}
		if report.Today != "2026-12-20" || len(report.Days) != 2 || report.Days[0].Day != "2026-12-19" || report.Days[0].meter != (meter{5, 5, 2, 0, 12}) || report.Days[1].Day != report.Today {
			t.Fatal(raw)
		}
		d := report.Days[1]
		if report.TodayUsage != d.meter {
			t.Fatal(raw)
		}
		if query == "" {
			if report.KeyInfo != nil || report.Total != (meter{16, 17, 9, 4, 46}) || d.meter != (meter{11, 12, 7, 4, 34}) || len(d.Keys) != 2 || len(d.Models) != 2 {
				t.Fatal(raw)
			}
			keys := map[string]int64{}
			for _, k := range d.Keys {
				if k.Name != "same" {
					t.Fatal(raw)
				}
				keys[k.ID] = k.Total
			}
			if keys[a.ID] != 22 || keys[b.ID] != 12 || d.Models[0].Model != "m" || d.Models[0].Total != 24 || d.Models[1].meter != (meter{1, 2, 3, 4, 10}) {
				t.Fatal(raw)
			}
		} else {
			l := report.KeyInfo
			if l == nil || l.ID != a.ID || l.Status != "revoked" || l.Revoked != revoked || l.Issued != a.Issued || l.Expires != a.Expires || l.Purpose != "audit" || l.Used != 34 || l.Quota != 100 || report.Total.Total != 34 || len(report.Models) != 2 || report.Models[0].Total != 24 || d.Total != 22 || len(d.Models) != 2 {
				t.Fatal(raw)
			}
		}
	}
	read("")
	read("?key_id=" + a.ID)
	now = now.Add(24 * time.Hour)
	var expired struct {
		TodayUsage meter `json:"today_usage"`
		Lease      leaseView
	}
	raw := invoke(t, h, auditPath+"?key_id="+b.ID, "admin", "", 200)
	if json.Unmarshal([]byte(raw), &expired) != nil || expired.Lease.Status != "expired" || expired.Lease.Used != 12 || expired.TodayUsage != (meter{}) {
		t.Fatal("expired lease or stale daily usage")
	}
}

func TestAuditEmptyAndInvalid(t *testing.T) {
	h, _ := gateway(t, "openai", func(http.ResponseWriter, *http.Request) {})
	var leases []leaseView
	if json.Unmarshal([]byte(invoke(t, h, "/admin/leases", "admin", "", 200)), &leases) != nil || len(leases) != 1 {
		t.Fatal("lease")
	}
	for _, q := range []string{"", "?key_id=" + leases[0].ID} {
		raw := invoke(t, h, auditPath+q, "admin", "", 200)
		if !strings.Contains(raw, `"days":[]`) || !strings.Contains(raw, `"models":[]`) || strings.Contains(raw, leases[0].Key) {
			t.Fatal("empty audit or key exposure")
		}
	}
	invoke(t, h, auditPath+"?key_id=missing", "admin", "", 404)
	for _, q := range []string{"?key_id=", "?key_id=a&key_id=b", "?key_id=%zz", "?name=x"} {
		invoke(t, h, auditPath+q, "admin", "", 400)
	}
	invoke(t, h, auditPath, "admin", "{}", 405)
}

func TestAuditUpgradeV4(t *testing.T) {
	path := t.TempDir() + "/db"
	db, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`ALTER TABLE leases DROP COLUMN revoked_at;
 PRAGMA user_version=4;
 INSERT INTO leases(id,key_hash,issue,models,quota,issued_at,expires_at,status) VALUES('old',?,'legacy','["m"]',100,1000,9000,'revoked');
 INSERT INTO channels(name,models) VALUES('legacy','["m"]');
 INSERT INTO usage_logs(lease_hash,channel,model,units,created_at) VALUES(?,'legacy','m',42,1)`, digest("old"), digest("old"))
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
	invoke(t, h, "/admin/leases/revoke", "admin", `{"id":"old"}`, 200)
	raw := invoke(t, h, auditPath+"?key_id=old", "admin", "", 200)
	for _, field := range []string{`"revoked_at":null`, `"status":"revoked"`, `"used_tokens":42`, `"total_tokens":42`, `"input_tokens":0`} {
		if !strings.Contains(raw, field) {
			t.Fatal(raw)
		}
	}
}
