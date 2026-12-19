package main

import "encoding/json"

// Clients concatenate each delta field independently, including when
// choices or parallel tool calls alternate between events.
type deltaField struct {
	choice int
	name   string
	tool   int
}

type streamGuard struct {
	key      string
	fallback []int
	matched  map[deltaField]int
}

// Build the KMP prefix table once per response. Each field then needs
// only a match length, without retaining output or delaying flushes.
func newStreamGuard(key string) *streamGuard {
	g := &streamGuard{key: key, fallback: make([]int, len(key)), matched: make(map[deltaField]int)}
	for i := 1; i < len(key); i++ {
		g.fallback[i] = g.advance(g.fallback[i-1], key[i])
	}
	return g
}

func (g *streamGuard) advance(n int, b byte) int {
	for n > 0 && g.key[n] != b {
		n = g.fallback[n-1]
	}
	if g.key[n] == b {
		n++
	}
	return n
}

func (g *streamGuard) accept(field deltaField, part string) bool {
	if part == "" {
		return true
	}
	n := g.matched[field]
	for i := 0; i < len(part); i++ {
		n = g.advance(n, part[i])
		if n == len(g.key) {
			return false
		}
	}
	if n == 0 {
		delete(g.matched, field)
	} else {
		// Bound state even if the upstream invents indices indefinitely.
		if len(g.matched) >= 4096 && g.matched[field] == 0 {
			return false
		}
		g.matched[field] = n
	}
	return true
}

func (g *streamGuard) safe(data string) bool {
	if g.key == "" {
		return true
	}
	var chunk struct {
		Choices []struct {
			Index int
			Delta struct {
				Content, Refusal, Reasoning string
				ReasoningContent            string                     `json:"reasoning_content"`
				Legacy                      struct{ Arguments string } `json:"function_call"`
				Tools                       []struct {
					Index    int
					Function struct{ Arguments string }
				} `json:"tool_calls"`
			}
		}
	}
	if json.Unmarshal([]byte(data), &chunk) != nil {
		return false
	}
	for _, c := range chunk.Choices {
		d := c.Delta
		if !g.accept(deltaField{c.Index, "content", 0}, d.Content) ||
			!g.accept(deltaField{c.Index, "refusal", 0}, d.Refusal) ||
			!g.accept(deltaField{c.Index, "reasoning", 0}, d.Reasoning) ||
			!g.accept(deltaField{c.Index, "reasoning_content", 0}, d.ReasoningContent) ||
			!g.accept(deltaField{c.Index, "function_call", 0}, d.Legacy.Arguments) {
			return false
		}
		for _, call := range d.Tools {
			if !g.accept(deltaField{c.Index, "tool_calls", call.Index}, call.Function.Arguments) {
				return false
			}
		}
	}
	return true
}
