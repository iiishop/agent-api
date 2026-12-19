package main

import (
	"encoding/json"
	"strconv"
)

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
	matched  map[deltaField]fieldState
}

// Build the KMP prefix table once per response. Each field then needs
// only fixed-size match and escape state, without retaining output or delaying flushes.
func newStreamGuard(key string) *streamGuard {
	g := &streamGuard{key: key, fallback: make([]int, len(key)), matched: make(map[deltaField]fieldState)}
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

type fieldState struct {
	raw      int
	argument argumentState
}

// Object keys and string values use the same JSON string syntax at every
// nesting level. Track one escape at a time, without buffering entire tokens.
type argumentState struct {
	quoted  bool
	escaped bool
	digits  int
	hex     [4]byte
	matched int
}

func (a *argumentState) consume(g *streamGuard, b byte) bool {
	switch {
	case !a.quoted:
		a.quoted = b == '"'
		return true
	case a.digits > 0:
		a.hex[4-a.digits] = b
		a.digits--
		if a.digits > 0 {
			return true
		}
		code, err := strconv.ParseUint(string(a.hex[:]), 16, 16)
		// Channel credentials contain printable ASCII only. Non-ASCII
		// characters (including surrogate pairs) break any partial match.
		if err != nil || code > 127 {
			a.matched = 0
			return true
		}
		b = byte(code)
	case a.escaped:
		a.escaped = false
		switch b {
		case 'u':
			a.digits = 4
			return true
		case '"', '/', '\\':
		default: // Escaped control characters cannot occur in a credential.
			a.matched = 0
			return true
		}
	case b == '\\':
		a.escaped = true
		return true
	case b == '"':
		*a = argumentState{}
		return true
	}
	a.matched = g.advance(a.matched, b)
	return a.matched != len(g.key)
}

func (g *streamGuard) accept(field deltaField, part string) bool {
	if part == "" {
		return true
	}
	state := g.matched[field]
	isArgument := field.name == "function_call" || field.name == "tool_calls"
	for i := 0; i < len(part); i++ {
		state.raw = g.advance(state.raw, part[i])
		if state.raw == len(g.key) || (isArgument && !state.argument.consume(g, part[i])) {
			return false
		}
	}
	if state.raw == 0 && !state.argument.quoted {
		delete(g.matched, field)
	} else {
		if _, exists := g.matched[field]; !exists && len(g.matched) >= 4096 {
			return false
		}
		g.matched[field] = state
	}
	return true
}

type toolArguments struct {
	Legacy struct{ Arguments string } `json:"function_call"`
	Tools  []struct {
		Index    int
		Function struct{ Arguments string }
	} `json:"tool_calls"`
}

func (g *streamGuard) arguments(choice int, tools toolArguments, stream bool) bool {
	if !g.accept(deltaField{choice, "function_call", 0}, tools.Legacy.Arguments) {
		return false
	}
	for i, call := range tools.Tools {
		// Full messages use array position. Only deltas require an index.
		if stream {
			i = call.Index
		}
		if !g.accept(deltaField{choice, "tool_calls", i}, call.Function.Arguments) {
			return false
		}
	}
	return true
}

func (g *streamGuard) safe(data string) bool {
	if g.key == "" {
		return true
	}
	var chunk struct {
		Choices []struct {
			Index   int
			Message *toolArguments
			Delta   struct {
				Content, Refusal, Reasoning string
				ReasoningContent            string `json:"reasoning_content"`
				toolArguments
			}
		}
	}
	if json.Unmarshal([]byte(data), &chunk) != nil {
		return false
	}
	for i, c := range chunk.Choices {
		if c.Message != nil && !g.arguments(i, *c.Message, false) {
			return false
		}
		d := c.Delta
		if !g.accept(deltaField{c.Index, "content", 0}, d.Content) ||
			!g.accept(deltaField{c.Index, "refusal", 0}, d.Refusal) ||
			!g.accept(deltaField{c.Index, "reasoning", 0}, d.Reasoning) ||
			!g.accept(deltaField{c.Index, "reasoning_content", 0}, d.ReasoningContent) ||
			!g.arguments(c.Index, d.toolArguments, true) {
			return false
		}
	}
	return true
}
