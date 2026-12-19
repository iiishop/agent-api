package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type clientField struct {
	choice, tool int
	kind         string
}

// Collect all output even if the server subsequently signalled failure.
func clientFragments(t *testing.T, body string) map[clientField][]string {
	t.Helper()
	type message struct {
		Content string
		Legacy  struct{ Arguments string } `json:"function_call"`
		Calls   []struct {
			Index    int
			Function struct{ Arguments string }
		} `json:"tool_calls"`
	}
	out := map[clientField][]string{}
	add := func(f clientField, p string) {
		if p != "" {
			out[f] = append(out[f], p)
		}
	}
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimPrefix(line, "data: ")
		if line == "" || line == "[DONE]" {
			continue
		}
		var envelope struct {
			Choices []struct {
				Index          int
				Message, Delta message
			}
		}
		if json.Unmarshal([]byte(line), &envelope) != nil {
			t.Fatal("invalid envelope")
		}
		for _, c := range envelope.Choices {
			for _, m := range []message{c.Message, c.Delta} {
				add(clientField{c.Index, 0, "text"}, m.Content)
				add(clientField{c.Index, 0, "legacy"}, m.Legacy.Arguments)
				for _, call := range m.Calls {
					add(clientField{c.Index, call.Index, "tool"}, call.Function.Arguments)
				}
			}
		}
	}
	for field, parts := range out {
		assembled := strings.Join(parts, "")
		if strings.Contains(assembled, secret) {
			t.Fatal("client reconstructed credential")
		}
		if field.kind == "text" {
			continue
		}
		// Tokens include object keys and values even in incomplete objects.
		decoder := json.NewDecoder(strings.NewReader(assembled))
		for {
			token, err := decoder.Token()
			if err != nil {
				break
			}
			if s, ok := token.(string); ok && strings.Contains(s, secret) {
				t.Fatal("decoded argument exposed credential")
			}
		}
	}
	return out
}

func TestEscapedArguments(t *testing.T) {
	for _, kind := range []string{"openai", "ollama", "llama_server", "anthropic", "legacy"} {
		for _, stream := range []bool{false, true} {
			for _, asName := range []bool{false, true} {
				for _, echo := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/stream=%t/name=%t/echo=%t", kind, stream, asName, echo), func(t *testing.T) {
						checkArgument(t, kind, stream, asName, echo)
					})
				}
			}
		}
	}
}

func checkArgument(t *testing.T, kind string, stream, asName, echo bool) {
	provider := kind
	field := clientField{0, 0, "tool"}
	if kind == "legacy" {
		provider = "openai"
		field.kind = "legacy"
	}
	value := strings.Replace(secret, "-", `\u002d`, 1)
	if !echo {
		value = value[:len(value)-1] + "!"
	}
	prefix, suffix := `{"nested":[{"value":"`, `"}]}`
	if asName {
		prefix, suffix = `{"nested":[{"`, `":true}]}`
	}
	args := prefix + value + suffix
	split := strings.Index(args, `\u`)
	end := len(args) - len(suffix)
	parts := []string{args[:split+1], args[split+1 : split+4], args[split+4 : end-1], args[end-1 : end], suffix}
	h, key := gateway(t, provider, func(w http.ResponseWriter, r *http.Request) {
		emit := func(data string) { fmt.Fprintf(w, "data: %s\n\n", data) }
		if provider == "anthropic" {
			if !stream {
				fmt.Fprintf(w, `{"id":"msg","content":[{"type":"tool_use","id":"a","name":"f","input":%s}],"stop_reason":"tool_use"}`, args)
				return
			}
			emit(`{"type":"message_start","message":{"id":"msg"}}`)
			emit(`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"a","name":"f","input":{}}}`)
			for _, p := range parts {
				emit(fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":%q}}`, p))
			}
			emit(`{"type":"content_block_stop","index":0}`)
			emit(`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`)
			emit(`{"type":"message_stop"}`)
			return
		}
		envelope := func(name, p string) string {
			call := fmt.Sprintf(`"tool_calls":[{"index":0,"function":{"arguments":%q}}]`, p)
			if kind == "legacy" {
				call = fmt.Sprintf(`"function_call":{"arguments":%q}`, p)
			}
			return fmt.Sprintf(`{"choices":[{"index":0,"%s":{%s}}]}`, name, call)
		}
		if !stream {
			fmt.Fprint(w, envelope("message", args))
			return
		}
		for i, p := range parts {
			emit(envelope("delta", p))
			if i == 1 {
				emit(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"{}"}}]}},{"index":1,"delta":{"function_call":{"arguments":"{}"},"tool_calls":[{"index":0,"function":{"arguments":"{}"}}]}}]}`)
			}
		}
		emit("[DONE]")
	})
	body, status, want := prompt, 200, []string{args}
	if stream {
		body = streamPrompt()
		want = parts
	}
	if echo {
		if stream {
			want = parts[:3]
		} else {
			status = 502
			want = nil
		}
	}
	got := invoke(t, h, chatPath, key, body, status)
	received := clientFragments(t, got)[field]
	if !slices.Equal(received, want) {
		t.Fatal("wrong fragments delivered before termination")
	}
	if stream && (strings.Contains(got, "[DONE]") == echo || strings.Contains(got, "upstream_error") != echo) {
		t.Fatal("wrong stream termination")
	}
	if !echo && !json.Valid([]byte(strings.Join(received, ""))) {
		t.Fatal("invalid arguments")
	}
}

func TestFirstEventEscapedArgument(t *testing.T) {
	h, key := gateway(t, "openai", func(w http.ResponseWriter, r *http.Request) {
		args := `{"value":"` + strings.Replace(secret, "-", `\u002d`, 1) + `"}`
		fmt.Fprintf(w, "data: "+`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":%q}}]}}]}`+"\n\ndata: [DONE]\n\n", args)
	})
	got := invoke(t, h, chatPath, key, streamPrompt(), 502)
	if len(clientFragments(t, got)) != 0 || strings.Contains(got, "[DONE]") {
		t.Fatal("unsafe first event")
	}
}

func TestArgumentStateLimit(t *testing.T) {
	g := newStreamGuard(secret)
	for i := 0; i < 4096; i++ {
		if !g.accept(deltaField{0, "tool_calls", i}, `{"value":"`) {
			t.Fatal("unexpected rejection")
		}
	}
	if g.accept(deltaField{0, "tool_calls", 4096}, `{"value":"`) {
		t.Fatal("state limit exceeded")
	}
	if !g.accept(deltaField{0, "tool_calls", 1}, `"}`) || !g.accept(deltaField{0, "tool_calls", 4096}, `{"value":"`) {
		t.Fatal("idle field not reclaimed")
	}
}
