package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCompatibleRequestParameters(t *testing.T) {
	const params = `,"temperature":0, "top_p":0.85,"reasoning_effort":"high",
		"reasoning":{"effort":"high"},"thinking":{"type":"enabled","budget_tokens":1024},
		"response_format":{"type":"json_object"},"vendor_extra":[9007199254740993,null,{"enabled":false}]`
	plain := strings.TrimSuffix(prompt, "}") + params + `,"max_tokens":2048,"stream":false}`
	stream := strings.TrimSuffix(prompt, "}") + params + `,"max_completion_tokens":4096,"stream":true,"stream_options":{"include_usage":true}}`
	const reply = `{"choices":[{"message":{"content":"ok"}}],"usage":{"total_tokens":2}}`
	const events = "data: " + `{"choices":[{"delta":{"content":"ok"}}]}` + "\n\ndata: [DONE]\n\n"
	for _, kind := range []string{"openai", "ollama", "llama_server"} {
		t.Run(kind, func(t *testing.T) {
			h, key := gateway(t, kind, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || r.URL.Path != chatPath || r.Header.Get("Authorization") != "Bearer "+secret {
					t.Error("incorrect upstream request")
				}
				switch string(body) {
				case plain:
					io.WriteString(w, reply)
				case stream:
					if r.Header.Get("Accept") != "text/event-stream" {
						t.Error("missing SSE accept header")
					}
					io.WriteString(w, events)
				default:
					t.Error("changed request bytes")
				}
			})
			if invoke(t, h, chatPath, key, plain, 200) != reply {
				t.Error("changed JSON response")
			}
			if invoke(t, h, chatPath, key, stream, 200) != events {
				t.Error("changed SSE response")
			}
		})
	}
}

func TestAnthropicRequestParameters(t *testing.T) {
	const thinking = `{"type":"enabled","budget_tokens":2048}`
	const schema = `{"type":"object","properties":{},"additionalProperties":false}`
	base := strings.TrimSuffix(strings.Replace(prompt, `"required"`, `"auto"`, 1), "}")
	for _, tc := range []struct {
		name, params, want string
	}{
		{"manual", `"max_completion_tokens":8192,"thinking":` + thinking + `,"metadata":{"user_id":"demo"}`,
			`"max_tokens":8192,"stream":false,"thinking":` + thinking + `,"metadata":{"user_id":"demo"}`},
		{"adaptive", `"stream":true,"thinking":{"type":"adaptive"},"output_config":{"effort":"high"},"reasoning_effort":"low","cache_control":{"type":"ephemeral"}`,
			`"stream":true,"max_tokens":4096,"thinking":{"type":"adaptive"},"output_config":{"effort":"high"},"cache_control":{"type":"ephemeral"}`},
		{"disabled", `"thinking":{"type":"disabled"},"temperature":0,"top_k":5,"stop":"end","max_tokens":512`,
			`"stream":false,"thinking":{"type":"disabled"},"temperature":0,"top_k":5,"stop_sequences":["end"],"max_tokens":512`},
		{"schema", `"reasoning_effort":"medium","response_format":{"type":"json_schema","json_schema":{"name":"result","strict":true,"schema":` + schema + `}}`,
			`"stream":false,"max_tokens":4096,"output_config":{"effort":"medium","format":{"type":"json_schema","schema":` + schema + `}}`},
		{"nested effort", `"reasoning":{"effort":"low"},"top_p":0.99,"service_tier":"auto","stream_options":{"include_usage":true}`,
			`"stream":false,"max_tokens":4096,"output_config":{"effort":"low"},"top_p":0.99,"service_tier":"auto"`},
		{"native", `"stop_sequences":["end"],"output_config":{"format":{"type":"json_schema","schema":` + schema + `}},"reasoning_effort":"high"`,
			`"stream":false,"max_tokens":4096,"stop_sequences":["end"],"output_config":{"effort":"high","format":{"type":"json_schema","schema":` + schema + `}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var want object
			if err := json.Unmarshal([]byte(`{"model":"m","system":"rules","messages":[
				{"role":"user","content":"hi"},
				{"role":"assistant","content":[{"type":"tool_use","id":"old","name":"f","input":{}}]},
				{"role":"user","content":[{"type":"tool_result","tool_use_id":"old","content":"ok"}]}],
				"tools":[{"name":"f","description":"","input_schema":{"type":"object"}}],
				"tool_choice":{"type":"auto"},`+tc.want+`}`), &want); err != nil {
				t.Fatal(err)
			}
			h, key := gateway(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
				var got object
				if r.URL.Path != "/v1/messages" || r.Header.Get("X-Api-Key") != secret || json.NewDecoder(r.Body).Decode(&got) != nil {
					t.Error("invalid Messages request")
				}
				for k, v := range want {
					if !reflect.DeepEqual(got[k], v) {
						t.Errorf("missing or changed %s on /v1/messages", k)
					}
				}
				for k := range got {
					if _, ok := want[k]; !ok {
						t.Errorf("unexpected Messages field %s", k)
					}
				}
				if want["stream"] == true {
					if r.Header.Get("Accept") != "text/event-stream" {
						t.Error("missing SSE accept header")
					}
					for _, event := range []string{
						`{"type":"message_start","message":{"id":"msg"}}`,
						`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
						`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"answer"}}`,
						`{"type":"content_block_stop","index":0}`,
						`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`,
						`{"type":"message_stop"}`,
					} {
						fmt.Fprintf(w, "data: %s\n\n", event)
					}
					return
				}
				io.WriteString(w, `{"id":"msg","content":[{"type":"text","text":"answer"}],"stop_reason":"end_turn"}`)
			})
			got := invoke(t, h, chatPath, key, base+","+tc.params+"}", 200)
			if !strings.Contains(got, `"content":"answer"`) || strings.HasSuffix(got, "data: [DONE]\n\n") != want["stream"] {
				t.Error("incorrect reply or stream termination")
			}
		})
	}
}

func TestRequestParameterErrors(t *testing.T) {
	for _, kind := range []string{"openai", "ollama", "llama_server", "anthropic"} {
		t.Run(kind, func(t *testing.T) {
			var calls atomic.Int32
			h, key := gateway(t, kind, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(429)
				fmt.Fprintf(w, `{"error":%q}`, secret)
			})
			body := strings.TrimSuffix(prompt, "}") + `,"thinking":{"type":"disabled"}`
			invoke(t, h, chatPath, key, body+`,"stream":true,"stream":false}`, 400)
			if kind == "anthropic" {
				invoke(t, h, chatPath, key, body+`,"output_config":[]}`, 400)
			}
			if calls.Load() != 0 {
				t.Fatal("invalid parameters reached upstream")
			}
			got := invoke(t, h, chatPath, key, body+`,"stream":true}`, 429)
			if calls.Load() != 1 || strings.TrimSpace(got) != `{"error":"Too Many Requests"}` {
				t.Error("expected one upstream call and a sanitized error")
			}
			logs := invoke(t, h, "/admin/usage?group=logs", "admin", "", 200)
			if strings.Count(logs, `"status":"upstream_429"`) != 1 || !strings.Contains(logs, `"total_tokens":0`) || strings.Contains(logs, key) {
				t.Fatal("upstream rejection ledger")
			}
			invoke(t, h, "/admin/settings", "admin", `{"global_limit":0}`, 200)
			if got := invoke(t, h, chatPath, key, body+"}", 429); strings.TrimSpace(got) != `{"error":"Too Many Requests"}` || calls.Load() != 1 || invoke(t, h, "/admin/usage?group=logs", "admin", "", 200) != logs {
				t.Fatal("local rejection reached upstream or changed ledger")
			}
			t.Logf("upstream 429 calls=%d, local 429 delta=0", calls.Load())
		})
	}
}
