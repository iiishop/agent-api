package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestSplitCredential(t *testing.T) {
	for _, kind := range []string{"openai", "anthropic", "ollama", "llama_server"} {
		for _, tool := range []bool{false, true} {
			for _, echo := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/tool=%t/echo=%t", kind, tool, echo), func(t *testing.T) {
					end := secret[10:]
					if !echo {
						end = end[:len(end)-1] + "!"
					}
					parts := []string{"before " + secret[:2], secret[2:10], end + " after"}
					if tool {
						parts[0] = `{"value":"` + parts[0]
						parts[2] += `"}`
					}
					h, key := gateway(t, kind, func(w http.ResponseWriter, r *http.Request) {
						emit := func(data string) { fmt.Fprintf(w, "data: %s\n\n", data) }
						if kind == "anthropic" {
							emit(`{"type":"message_start","message":{"id":"msg"}}`)
							block := `{"type":"text","text":""}`
							field := `"type":"text_delta","text"`
							if tool {
								block = `{"type":"tool_use","name":"f","id":"a","input":{}}`
								field = `"type":"input_json_delta","partial_json"`
							}
							emit(fmt.Sprintf(`{"type":"content_block_start","index":0,"content_block":%s}`, block))
							for _, p := range parts {
								emit(fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{%s:%q}}`, field, p))
							}
							emit(`{"type":"content_block_stop","index":0}`)
							emit(`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`)
							emit(`{"type":"message_stop"}`)
							return
						}
						for i, p := range parts {
							delta := fmt.Sprintf(`{"content":%q}`, p)
							if tool {
								delta = fmt.Sprintf(`{"tool_calls":[{"index":2,"function":{"arguments":%q}}]}`, p)
							}
							emit(fmt.Sprintf(`{"choices":[{"index":1,"delta":%s}]}`, delta))
							if i == 0 {
								// Neither a different choice nor another tool can finish or reset this prefix.
								emit(fmt.Sprintf(`{"choices":[{"index":0,"delta":{"content":%q,"tool_calls":[{"index":2,"function":{"arguments":%q}}]}},{"index":1,"delta":{"tool_calls":[{"index":0,"function":{"arguments":%q}}]}}]}`, secret[2:], secret[2:], secret[2:]))
							}
						}
						emit("[DONE]")
					})
					got := invoke(t, h, chatPath, key, streamPrompt(), 200)
					clientFragments(t, got)
					if echo {
						if strings.Contains(got, "[DONE]") || strings.Contains(got, end+" after") || !strings.Contains(got, "upstream_error") {
							t.Fatal("credential-completing event must be blocked")
						}
					} else {
						if !strings.HasSuffix(got, "data: [DONE]\n\n") {
							t.Fatal("normal stream truncated")
						}
						for _, part := range parts {
							if !strings.Contains(got, fmt.Sprintf("%q", part)) {
								t.Fatal("normal fragment changed")
							}
						}
					}
				})
			}
		}
	}
}

func TestStreamGuardOverlappingPrefix(t *testing.T) {
	guard := newStreamGuard("ababc")
	for _, chunk := range []string{
		`{"choices":[{"delta":{"content":"other abab"}}]}`,
		`{"choices":[{"delta":{"content":"ab"}}]}`,
		`{"choices":[{"delta":{"content":null}}]}`,
	} {
		if !guard.safe(chunk) {
			t.Fatal("incomplete match rejected")
		}
	}
	if guard.safe(`{"choices":[{"delta":{"content":"\u0063!"}}]}`) {
		t.Fatal("overlapping credential missed")
	}
}
