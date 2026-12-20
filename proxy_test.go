package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const chatPath = "/v1/chat/completions"
const secret = "synthetic-upstream-token"
const prompt = `{"model":"m","messages":[{"role":"system","content":"rules"},{"role":"user","content":"hi"},{"role":"assistant","content":null,"tool_calls":[{"id":"old","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"old","content":"ok"}],"tools":[{"type":"function","function":{"name":"f","parameters":{"type":"object"}}}],"tool_choice":"required"}`

func invoke(t *testing.T, h http.Handler, path, key, body string, status int) string {
	t.Helper()
	method := "POST"
	if body == "" {
		method = "GET"
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != status || strings.Contains(w.Body.String()+fmt.Sprint(w.Header()), secret) {
		t.Fatalf("%s status %d, want %d or unsafe response", path, w.Code, status)
	}
	return w.Body.String()
}
func gateway(t *testing.T, kind string, fn http.HandlerFunc) (http.Handler, string) {
	t.Helper()
	s := httptest.NewServer(fn)
	t.Cleanup(s.Close)
	db, err := openStore(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	h := routes(db, "admin", "", time.Now)
	invoke(t, h, "/admin/channels", "admin", fmt.Sprintf(`{"name":"a","models":["m","hidden"],"type":%q,"base_url":%q,"api_key":%q}`, kind, s.URL, secret), 201)
	if !strings.Contains(invoke(t, h, "/admin/channels", "admin", "", 200), `"has_api_key":true`) {
		t.Fatal("missing key indicator")
	}
	var l struct{ Key string }
	json.Unmarshal([]byte(invoke(t, h, "/admin/leases", "admin", `{"issue":"demo","models":["m","off"],"ttl":"1h","limit":10}`, 201)), &l)
	return h, l.Key
}
func TestProxyRedirect(t *testing.T) {
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("followed redirect") }))
	defer sink.Close()
	h, key := gateway(t, "anthropic", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, sink.URL, 307) })
	invoke(t, h, chatPath, key, prompt, 502)
}
func TestProxyCancel(t *testing.T) {
	cancelled := make(chan struct{})
	h, key := gateway(t, "openai", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		// A split Unicode escape must flush even with no next event.
		fmt.Fprintf(w, "data: "+`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":%q}}]}}]}`+"\n\n", `{"value":"synthetic\u00`)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(cancelled)
		case <-time.After(4 * time.Second):
			t.Error("upstream timeout")
		}
	})
	s := httptest.NewServer(h)
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", s.URL+chatPath, strings.NewReader(streamPrompt()))
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || !strings.Contains(line, `synthetic\\u00`) {
		t.Fatal("fragment not flushed")
	}
	resp.Body.Close()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("upstream still active")
	}
}
func streamPrompt() string { return strings.TrimSuffix(prompt, "}") + `,"stream":true}` }
func TestProxyAnthropic(t *testing.T) {
	h, key := gateway(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/messages" || r.Header.Get("X-Api-Key") != secret || r.Header.Get("Authorization") != "" || r.Header.Get("Anthropic-Version") != "2023-06-01" {
			t.Error("wrong endpoint/auth")
		}
		for _, part := range []string{`"system":"rules"`, `"tool_use_id":"old"`, `"type":"tool_result"`, `"type":"tool_use"`, `"input_schema"`, `"type":"any"`} {
			if !bytes.Contains(body, []byte(part)) {
				t.Errorf("missing %s", part)
			}
		}
		if !bytes.Contains(body, []byte(`"stream":true`)) {
			fmt.Fprint(w, `{"id":"msg","content":[{"type":"text","text":"answer"},{"type":"tool_use","id":"new","name":"f","input":{"x":1}}],"stop_reason":"tool_use","usage":{"input_tokens":3,"output_tokens":4}}`)
			return
		}
		for _, event := range []string{
			`{"type":"message_start","message":{"id":"msg","usage":{"input_tokens":3}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"answer"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","name":"f","id":"new","input":{}}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"x\":"}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"1}"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":4}}`,
			`{"type":"message_stop"}`} {
			fmt.Fprintf(w, "data: %s\n\n", event)
		}
	})
	for _, body := range []string{prompt, streamPrompt()} {
		got := invoke(t, h, chatPath, key, body, 200)
		for _, part := range []string{"answer", `"id":"new"`, `"finish_reason":"tool_calls"`, `"total_tokens":7`} {
			if !strings.Contains(got, part) {
				t.Errorf("missing %s", part)
			}
		}
		if body == prompt {
			if !strings.Contains(got, `"arguments":"{\"x\":1}"`) {
				t.Error("wrong input")
			}
			continue
		}
		args := ""
		for _, line := range strings.Split(got, "\n") {
			if !strings.HasPrefix(line, "data: {") {
				continue
			}
			var chunk struct {
				Choices []struct {
					Delta struct {
						Calls []struct {
							Index    int
							Function struct{ Arguments string }
						} `json:"tool_calls"`
					}
				}
			}
			if json.Unmarshal([]byte(line[6:]), &chunk) != nil {
				t.Fatal("bad chunk")
			}
			for _, c := range chunk.Choices {
				for _, call := range c.Delta.Calls {
					if call.Index != 0 {
						t.Error("wrong tool index")
					}
					args += call.Function.Arguments
				}
			}
		}
		if args != `{"x":1}` || !strings.HasSuffix(got, "data: [DONE]\n\n") {
			t.Fatal("incomplete stream")
		}
	}
}
func TestProxyCompatible(t *testing.T) {
	for _, kind := range []string{"openai", "ollama", "llama_server"} {
		t.Run(kind, func(t *testing.T) {
			const result = `{"choices":[{"message":{"tool_calls":[{"function":{"arguments":"{}"}}]}}],"usage":{"total_tokens":4}}`
			const stream = "data: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{"}}]}}]}` + "\n\ndata: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]}}],"usage":{"total_tokens":4}}` + "\n\ndata: [DONE]\n\n"
			h, key := gateway(t, kind, func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+secret || r.Header.Get("X-Api-Key") != "" {
					t.Error("bad request")
				}
				switch string(b) {
				case prompt:
					io.WriteString(w, result)
				case streamPrompt():
					io.WriteString(w, stream)
				default:
					t.Error("unexpected request")
				}
			})
			invoke(t, h, "/admin/channels", "admin", `{"name":"z","models":["m"],"base_url":"http://127.0.0.1:1/v1"}`, 201)
			invoke(t, h, "/admin/channels", "admin", `{"name":"0","models":["off"],"disabled":true,"base_url":"http://127.0.0.1:1"}`, 201)
			for input, want := range map[string]string{prompt: result, streamPrompt(): stream} {
				if got := invoke(t, h, chatPath, key, input, 200); got != want {
					t.Error("changed response")
				}
			}
			for _, id := range []string{"hidden", "off", "unknown"} {
				invoke(t, h, chatPath, key, strings.Replace(prompt, `"m"`, fmt.Sprintf("%q", id), 1), 403)
			}
			for _, bad := range []string{"", "admin", "other"} {
				invoke(t, h, chatPath, bad, prompt, 401)
			}
			invoke(t, h, "/admin/leases/revoke", "admin", fmt.Sprintf(`{"key":%q}`, key), 200)
			invoke(t, h, chatPath, key, prompt, 401)
		})
	}
}
func TestProxyLegacy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE channels(name TEXT PRIMARY KEY,models TEXT,disabled INTEGER);
 CREATE TABLE leases(key_hash BLOB PRIMARY KEY,issue TEXT,models TEXT,quota INTEGER,issued_at INTEGER,expires_at INTEGER,status TEXT);
 INSERT INTO channels VALUES('old','["m"]',0);
 INSERT INTO leases VALUES(?,'demo','["m"]',10,0,100,'active')`, digest("old-key"))
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.UnixMilli(1)
	h := routes(db, "admin", "", func() time.Time { return now })
	if !strings.Contains(invoke(t, h, "/v1/models", "old-key", "", 200), `"id":"m"`) {
		t.Fatal("missing legacy model")
	}
	invoke(t, h, chatPath, "old-key", prompt, 403)
	now = time.UnixMilli(100)
	invoke(t, h, chatPath, "old-key", prompt, 401)
}
func TestProxyRedaction(t *testing.T) {
	for _, code := range []int{200, 429} {
		h, key := gateway(t, "openai", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Key", secret)
			w.WriteHeader(code)
			fmt.Fprintf(w, `{"error":%q}`, secret)
		})
		want := 502
		if code == 429 {
			want = code
		}
		invoke(t, h, chatPath, key, prompt, want)
	}
}

func TestProxyToolWithoutContent(t *testing.T) {
	h, key := gateway(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"id":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`)
	})
	invoke(t, h, chatPath, key, strings.Replace(prompt, `"content":null,`, "", 1), 200)
}
func TestProxyStreamError(t *testing.T) {
	h, key := gateway(t, "openai", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "data: {}\n\ndata: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", secret)
	})
	got := invoke(t, h, chatPath, key, streamPrompt(), 200)
	if strings.Contains(got, "[DONE]") || !strings.Contains(got, "upstream_error") {
		t.Fatal("incorrect stream failure")
	}
}
func TestProxyNoKey(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.URL.Path != chatPath {
			t.Error("unexpected local request")
		}
		io.WriteString(w, `{"choices":[]}`)
	}))
	defer s.Close()
	h, key := gateway(t, "openai", func(w http.ResponseWriter, r *http.Request) { t.Error("wrong route") })
	invoke(t, h, "/admin/channels", "admin", fmt.Sprintf(`{"name":"0","type":"ollama","models":["m"],"base_url":"%s/v1/"}`, s.URL), 201)
	invoke(t, h, chatPath, key, prompt, 200)
	invoke(t, h, chatPath, key, `{"model":"m","model":"hidden"}`, 400)
	invoke(t, h, "/admin/channels", "admin", `{"name":"bad","models":["m"],"base_url":"https://user:password@localhost"}`, 400)
	invoke(t, h, "/admin/channels", "admin", `{"name":"bad","models":["m"],"base_url":"http://localhost","api_key":"admin"}`, 400)
}

func TestProxyMultipleTools(t *testing.T) {
	h, key := gateway(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte(`"tool_choice":{"name":"f","type":"tool"}`)) {
			t.Error("lost named tool selection")
		}
		for _, event := range []string{
			`{"type":"message_start","message":{"id":"msg"}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"f","id":"a","input":{}}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","name":"f","id":"b","input":{}}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"x\":2}"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`,
			`{"type":"message_stop"}`} {
			fmt.Fprintf(w, "data: %s\n\n", event)
		}
	})
	got := invoke(t, h, chatPath, key, strings.Replace(streamPrompt(), `"required"`, `{"type":"function","function":{"name":"f"}}`, 1), 200)
	for _, part := range []string{`"arguments":"{}"},"index":0`, `"arguments":"{\"x\":2}"},"index":1`, "[DONE]"} {
		if !strings.Contains(got, part) {
			t.Errorf("missing %s", part)
		}
	}
}

func TestUpstreamEndpoint(t *testing.T) {
	for _, prefix := range []string{"", "/gateway/team"} {
		for _, suffix := range []string{"", "/", "/v1", "/v1/"} {
			base := "https://example.invalid" + prefix
			d := upstream{base: base + suffix}
			for _, path := range []string{"/models", "/messages", "/chat/completions"} {
				if got := d.endpoint(path); got != base+"/v1"+path {
					t.Errorf("%s + %s: %s", d.base, path, got)
				}
			}
		}
	}
}
