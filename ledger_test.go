package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestHardGate(t *testing.T) {
	for _, scope := range []string{"key", "channel", "global"} {
		t.Run(scope, func(t *testing.T) {
			var count atomic.Int32
			started, release := make(chan struct{}), make(chan struct{})
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if count.Add(1) == 1 {
					close(started)
					<-release
				}
				fmt.Fprint(w, `{"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":2}}}`)
			}))
			defer s.Close()
			path := t.TempDir() + "/db"
			db, err := openStore(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			h := routes(db, "admin", "", time.Now)
			limit, extra := 10, ""
			if scope != "key" {
				limit = 100
			}
			if scope == "channel" {
				extra = `,"quota":10`
			}
			invoke(t, h, "/admin/channels", "admin", fmt.Sprintf(`{"name":"a","models":["m"],"base_url":%q%s}`, s.URL, extra), 201)
			if scope == "global" {
				invoke(t, h, "/admin/settings", "admin", `{"global_limit":10}`, 200)
			}
			issue := func() string {
				var l struct{ Key string }
				json.Unmarshal([]byte(invoke(t, h, "/admin/leases", "admin", fmt.Sprintf(`{"issue":"one","models":["m"],"ttl":"1h","limit":%d}`, limit), 201)), &l)
				return l.Key
			}
			key := issue()
			other := key
			if scope != "key" {
				other = issue()
			}
			db2, err := openStore(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db2.Close()
			h2 := routes(db2, "admin", "", time.Now)
			done := make(chan int, 1)
			req := httptest.NewRequest("POST", chatPath, strings.NewReader(prompt))
			req.Header.Set("Authorization", "Bearer "+key)
			go func() { w := httptest.NewRecorder(); h.ServeHTTP(w, req); done <- w.Code }()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				close(release)
				t.Fatal("no request")
			}
			func() {
				defer func() {
					close(release)
					if code := <-done; code != 200 {
						t.Errorf("first request returned %d", code)
					}
				}()
				invoke(t, h2, chatPath, other, prompt, 429)
			}()
			invoke(t, h2, chatPath, other, prompt, 429)
			if count.Load() != 1 {
				t.Fatal(count.Load())
			}
			t.Logf("%s upstream=%d", scope, count.Load())
			for _, group := range []string{"key", "model", "day"} {
				data := invoke(t, h, "/admin/usage?group="+group, "admin", "", 200)
				for _, field := range []string{`"input_tokens":5`, `"output_tokens":3`, `"cache_read_tokens":2`, `"cache_write_tokens":0`, `"total_tokens":10`} {
					if !strings.Contains(data, field) {
						t.Fatal(data)
					}
				}
			}
		})
	}
}
func TestVersionOne(t *testing.T) {
	path := t.TempDir() + "/db"
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(schema+`ALTER TABLE channels ADD COLUMN type TEXT NOT NULL DEFAULT 'openai';
 ALTER TABLE channels ADD COLUMN base_url TEXT NOT NULL DEFAULT '';
 ALTER TABLE channels ADD COLUMN api_key TEXT NOT NULL DEFAULT '';
 PRAGMA user_version=1;
 INSERT INTO leases VALUES(?,'old','["m"]',5,0,20000,'active');`, digest("old"))
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := routes(db, "admin", "", func() time.Time { return time.Unix(10, 0) })
	invoke(t, h, "/v1/models", "old", "", 200)
	invoke(t, h, "/admin/channels", "admin", `{"name":"loop","models":["m"],"base_url":"http://127.0.0.1:1","api_key":"old"}`, 400)
	if !strings.Contains(invoke(t, h, "/admin/leases", "admin", "", 200), `"key_available":false`) {
		t.Fatal("missing marker")
	}
	invoke(t, h, "/admin/leases/revoke", "admin", `{"name":"old"}`, 200)
	invoke(t, h, "/v1/models", "old", "", 401)
}

func TestStreamSettlement(t *testing.T) {
	var calls atomic.Int32
	h, key := gateway(t, "openai", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.Copy(io.Discard, r.Body)
		fmt.Fprint(w, "data: "+`{"usage":{"prompt_tokens":7,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":2}}}`+"\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
			t.Error("cancel not propagated")
		}
	})
	server := httptest.NewServer(h)
	req, _ := http.NewRequest("POST", server.URL+chatPath, strings.NewReader(streamPrompt()))
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := server.Client().Do(req)
	if err != nil {
		server.Close()
		t.Fatal(err)
	}
	_, err = bufio.NewReader(resp.Body).ReadString('\n')
	resp.Body.Close()
	server.Close()
	if err != nil {
		t.Fatal(err)
	}
	logs := invoke(t, h, "/admin/usage?group=logs", "admin", "", 200)
	for _, field := range []string{`"status":"disconnected"`, `"total_tokens":10`, `"input_tokens":5`, `"cache_read_tokens":2`, `"output_tokens":3`} {
		if !strings.Contains(logs, field) {
			t.Fatal(logs)
		}
	}
	invoke(t, h, chatPath, key, prompt, 429)
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	t.Log(logs)
}

func TestAnthropicCache(t *testing.T) {
	h, key := gateway(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") == "" {
			fmt.Fprint(w, `{"id":"a","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4}}`)
			return
		}
		for _, line := range []string{
			`{"type":"message_start","message":{"id":"a","usage":{"input_tokens":1,"output_tokens":1,"cache_read_input_tokens":3,"cache_creation_input_tokens":4}}}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
			`{"type":"message_stop"}`} {
			fmt.Fprintf(w, "data: %s\n\n", line)
		}
	})
	var leases []leaseView
	if json.Unmarshal([]byte(invoke(t, h, "/admin/leases", "admin", "", 200)), &leases) != nil || len(leases) != 1 {
		t.Fatal("missing key")
	}
	invoke(t, h, chatPath, key, streamPrompt(), 200)
	invoke(t, h, chatPath, key, prompt, 429)
	var next leaseView
	if json.Unmarshal([]byte(invoke(t, h, "/admin/leases", "admin", `{"name":"next","purpose":"test","quota":10}`, 201)), &next) != nil {
		t.Fatal("invalid key")
	}
	invoke(t, h, chatPath, next.Key, prompt, 200)
	for _, id := range []string{leases[0].ID, next.ID} {
		for _, group := range []string{"model", "day"} {
			data := invoke(t, h, "/admin/usage?group="+group+"&key_id="+id, "admin", "", 200)
			var rows []meter
			if json.Unmarshal([]byte(data), &rows) != nil || len(rows) != 1 || rows[0] != (meter{1, 2, 3, 4, 10}) {
				t.Fatal(data)
			}
		}
	}
	invoke(t, h, "/admin/usage", key, "", 401)
}

func TestChannelGuardAndProbe(t *testing.T) {
	var count atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/models" || r.Header.Get("X-Api-Key") != secret {
			t.Error("wrong probe")
		}
		count.Add(1)
		fmt.Fprint(w, secret)
	}))
	defer s.Close()
	h, key := gateway(t, "openai", func(w http.ResponseWriter, r *http.Request) { t.Error("wrong target") })
	for _, base := range []string{"http://127.0.0.1:8080/v1/", "http://localhost.:8080", "http://[::1]:8080", "http://[::ffff:127.0.0.1]:8080", "http://0.0.0.0:08080"} {
		invoke(t, h, "/admin/channels", "admin", fmt.Sprintf(`{"name":"loop","models":["m"],"base_url":%q}`, base), 400)
	}
	invoke(t, h, "/admin/channels", "admin", fmt.Sprintf(`{"name":"loop","models":["m"],"base_url":%q,"api_key":%q}`, s.URL, key), 400)
	invoke(t, h, "/admin/channels", "admin", fmt.Sprintf(`{"type":"anthropic","name":"probe","models":["m"],"base_url":%q,"api_key":%q}`, s.URL+"/v1", secret), 201)
	invoke(t, h, "/admin/channels/probe", "admin", `{"name":"probe"}`, 200)
	if count.Load() != 1 {
		t.Fatal(count.Load())
	}
}

func TestAuditTTL(t *testing.T) {
	db, err := openStore(t.TempDir() + "/db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Unix(1000, 0)
	h := routes(db, "admin", "", func() time.Time { return now })
	issue := func() leaseView {
		var v leaseView
		if json.Unmarshal([]byte(invoke(t, h, "/admin/leases", "admin", `{"name":"a","purpose":"p","quota":10,"models":["m"],"ttl":"1s"}`, 201)), &v) != nil {
			t.Fatal("bad lease")
		}
		return v
	}
	v := issue()
	issue()
	invoke(t, h, "/admin/leases/revoke", "admin", `{"name":"a"}`, 409)
	invoke(t, h, "/v1/models", v.Key, "", 200)
	now = now.Add(time.Second)
	invoke(t, h, chatPath, v.Key, prompt, 401)
	if strings.TrimSpace(invoke(t, h, "/admin/leases", "admin", "", 200)) != "[]" {
		t.Fatal("expired lease visible")
	}
	all := invoke(t, h, "/admin/leases?all=true", "admin", "", 200)
	if strings.Contains(all, v.Key) || strings.Count(all, `"status":"expired"`) != 2 {
		t.Fatal("expired keys not redacted")
	}
}
