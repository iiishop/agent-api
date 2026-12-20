package main

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type object = map[string]any

var invalidMessage = errors.New("invalid message")

type function struct {
	Name        string
	Description string
	Parameters  json.RawMessage
	Arguments   string
}
type chatMessage struct {
	Role    string
	Content json.RawMessage
	ToolID  string `json:"tool_call_id"`
	Calls   []struct {
		ID       string
		Function function
	} `json:"tool_calls"`
}

func textContent(raw json.RawMessage) (string, error) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, nil
	}
	var parts []struct{ Type, Text string }
	if json.Unmarshal(raw, &parts) != nil {
		return "", invalidMessage
	}
	var b strings.Builder
	for _, part := range parts {
		if part.Type != "text" {
			return "", invalidMessage
		}
		b.WriteString(part.Text)
	}
	return b.String(), nil
}

func messagesRequest(data []byte) ([]byte, error) {
	var in struct {
		Model         string
		Messages      []chatMessage
		Tools         []struct{ Function function }
		Choice        any `json:"tool_choice"`
		Stream        bool
		Max           int `json:"max_tokens"`
		CompletionMax int `json:"max_completion_tokens"`
		Temperature   *float64
		TopP          *float64 `json:"top_p"`
		Stop          any
		Thinking      json.RawMessage
		Metadata      json.RawMessage
		TopK          json.RawMessage            `json:"top_k"`
		StopSequences json.RawMessage            `json:"stop_sequences"`
		CacheControl  json.RawMessage            `json:"cache_control"`
		ServiceTier   json.RawMessage            `json:"service_tier"`
		OutputConfig  map[string]json.RawMessage `json:"output_config"`
		Effort        string                     `json:"reasoning_effort"`
		Reasoning     struct{ Effort string }
		Format        struct {
			Type       string
			JSONSchema struct {
				Schema json.RawMessage
			} `json:"json_schema"`
		} `json:"response_format"`
	}
	if json.Unmarshal(data, &in) != nil {
		return nil, invalidMessage
	}
	if in.Max == 0 {
		in.Max = in.CompletionMax
	}
	if in.Max == 0 {
		in.Max = 4096
	}
	out := object{"model": in.Model, "stream": in.Stream, "max_tokens": in.Max}
	// Forward native Messages options without decoding their nested values.
	for name, value := range map[string]json.RawMessage{
		"thinking": in.Thinking, "metadata": in.Metadata, "top_k": in.TopK,
		"cache_control": in.CacheControl, "service_tier": in.ServiceTier,
	} {
		if value != nil {
			out[name] = value
		}
	}
	// Effort is independent of the thinking budget. Explicit Messages fields win.
	config := object{}
	if in.Effort == "" {
		in.Effort = in.Reasoning.Effort
	}
	if in.Effort != "" {
		config["effort"] = in.Effort
	}
	if in.Format.Type == "json_schema" && in.Format.JSONSchema.Schema != nil {
		config["format"] = object{"type": "json_schema", "schema": in.Format.JSONSchema.Schema}
	}
	for name, value := range in.OutputConfig {
		config[name] = value
	}
	if len(config) > 0 || in.OutputConfig != nil {
		out["output_config"] = config
	}
	if in.Temperature != nil {
		out["temperature"] = in.Temperature
	}
	if in.TopP != nil {
		out["top_p"] = in.TopP
	}
	if in.StopSequences != nil {
		out["stop_sequences"] = in.StopSequences
	} else if in.Stop != nil {
		if s, ok := in.Stop.(string); ok {
			out["stop_sequences"] = []string{s}
		} else {
			out["stop_sequences"] = in.Stop
		}
	}
	var system []string
	var messages []object
	var results []object
	for _, m := range in.Messages {
		if m.Role == "assistant" && len(m.Calls) > 0 && m.Content == nil {
			m.Content = json.RawMessage("null")
		}
		text, err := textContent(m.Content)
		if err != nil {
			return nil, err
		}
		if m.Role == "tool" {
			if m.ToolID == "" {
				return nil, invalidMessage
			}
			results = append(results, object{"type": "tool_result", "tool_use_id": m.ToolID, "content": text})
			continue
		}
		if len(results) > 0 {
			messages = append(messages, object{"role": "user", "content": results})
			results = nil
		}
		switch m.Role {
		case "system", "developer":
			system = append(system, text)
			continue
		case "user", "assistant":
		default:
			return nil, invalidMessage
		}
		msg := object{"role": m.Role, "content": text}
		if len(m.Calls) > 0 {
			var blocks []object
			if text != "" {
				blocks = append(blocks, object{"type": "text", "text": text})
			}
			for _, call := range m.Calls {
				args := json.RawMessage(call.Function.Arguments)
				var input object
				if call.ID == "" || call.Function.Name == "" || json.Unmarshal(args, &input) != nil || input == nil {
					return nil, invalidMessage
				}
				blocks = append(blocks, object{"type": "tool_use", "id": call.ID, "name": call.Function.Name, "input": args})
			}
			msg["content"] = blocks
		}
		messages = append(messages, msg)
	}
	if len(results) > 0 {
		messages = append(messages, object{"role": "user", "content": results})
	}
	if len(messages) == 0 {
		return nil, invalidMessage
	}
	out["messages"] = messages
	if len(system) > 0 {
		out["system"] = strings.Join(system, "\n\n")
	}
	var tools []object
	for _, tool := range in.Tools {
		f := tool.Function
		if f.Name == "" {
			return nil, invalidMessage
		}
		if f.Parameters == nil {
			f.Parameters = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		tools = append(tools, object{"name": f.Name, "description": f.Description, "input_schema": f.Parameters})
	}
	if len(tools) > 0 {
		out["tools"] = tools
	}
	switch choice := in.Choice.(type) {
	case nil:
	case string:
		switch choice {
		case "required":
			choice = "any"
		case "none", "auto":
		default:
			return nil, invalidMessage
		}
		out["tool_choice"] = object{"type": choice}
	case object:
		f, _ := choice["function"].(object)
		name, _ := f["name"].(string)
		if name == "" {
			return nil, invalidMessage
		}
		out["tool_choice"] = object{"type": "tool", "name": name}
	default:
		return nil, invalidMessage
	}
	return json.Marshal(out)
}

type block struct {
	Type, Text, ID, Name string
	Input                json.RawMessage
}
type tokenUsage struct {
	Input  int `json:"input_tokens"`
	Output int `json:"output_tokens"`
}

func (u tokenUsage) tokens() object {
	return object{"prompt_tokens": u.Input, "completion_tokens": u.Output, "total_tokens": u.Input + u.Output}
}

type message struct {
	ID      string
	Content []block
	Reason  string `json:"stop_reason"`
	Usage   tokenUsage
}

func finish(reason string) string {
	switch reason {
	case "tool_use":
		return "tool_calls"
	case "max_tokens", "model_context_window_exceeded":
		return "length"
	case "refusal":
		return "content_filter"
	}
	return "stop"
}
func completion(data []byte, model string) ([]byte, error) {
	var m message
	if json.Unmarshal(data, &m) != nil || m.ID == "" || m.Content == nil {
		return nil, invalidMessage
	}
	var text strings.Builder
	var calls []object
	for _, b := range m.Content {
		switch b.Type {
		case "text":
			text.WriteString(b.Text)
		case "tool_use":
			calls = append(calls, object{"id": b.ID, "type": "function", "function": object{"name": b.Name, "arguments": string(b.Input)}})
		}
	}
	msg := object{"role": "assistant", "content": text.String()}
	if len(calls) > 0 {
		msg["tool_calls"] = calls
		if text.Len() == 0 {
			msg["content"] = nil
		}
	}
	choice := object{"index": 0, "message": msg, "finish_reason": finish(m.Reason)}
	return json.Marshal(object{"id": m.ID, "object": "chat.completion", "created": time.Now().Unix(), "model": model, "choices": []object{choice}, "usage": m.Usage.tokens()})
}

// Anthropic numbers all blocks. OpenAI numbers only tool calls.
// A tool with no deltas still needs a complete JSON argument object.
type messageStream struct {
	id, model                    string
	created                      int64
	tokenUsage                   tokenUsage
	tools, index                 int
	active, fragmented, finished bool
	initial                      string
}

func (s *messageStream) convert(data []byte) ([]byte, bool, error) {
	var e struct {
		Type    string
		Message message
		Index   int
		Block   block `json:"content_block"`
		Delta   struct {
			Type, Text string
			Partial    string `json:"partial_json"`
			Reason     string `json:"stop_reason"`
		}
		Usage tokenUsage
	}
	if json.Unmarshal(data, &e) != nil {
		return nil, false, invalidMessage
	}
	delta := object{}
	choice := object{"index": 0, "delta": delta, "finish_reason": nil}
	var tokens object
	arguments := func(fragment string) {
		delta["tool_calls"] = []object{{"index": s.tools - 1, "function": object{"arguments": fragment}}}
	}
	switch e.Type {
	case "message_start":
		s.id = e.Message.ID
		s.tokenUsage = e.Message.Usage
		delta["role"] = "assistant"
	case "content_block_start":
		b := e.Block
		switch b.Type {
		case "tool_use":
			delta["tool_calls"] = []object{{"index": s.tools, "id": b.ID, "type": "function", "function": object{"name": b.Name, "arguments": ""}}}
			s.tools++
			s.index = e.Index
			s.active = true
			s.fragmented = false
			s.initial = string(b.Input)
			if s.initial == "" {
				s.initial = "{}"
			}
		case "text":
			delta["content"] = b.Text
		default:
			return nil, false, nil
		}
	case "content_block_delta":
		switch e.Delta.Type {
		case "text_delta":
			delta["content"] = e.Delta.Text
		case "input_json_delta":
			if !s.active || s.index != e.Index {
				return nil, false, invalidMessage
			}
			if e.Delta.Partial != "" {
				s.fragmented = true
			}
			arguments(e.Delta.Partial)
		default:
			return nil, false, nil
		}
	case "content_block_stop":
		if !s.active {
			return nil, false, nil
		}
		if s.index != e.Index {
			return nil, false, invalidMessage
		}
		s.active = false
		if s.fragmented {
			return nil, false, nil
		}
		arguments(s.initial)
	case "message_delta":
		s.tokenUsage.Output = e.Usage.Output
		tokens = s.tokenUsage.tokens()
		choice["finish_reason"] = finish(e.Delta.Reason)
		s.finished = true
	case "message_stop":
		if !s.finished || s.active {
			return nil, false, invalidMessage
		}
		return nil, true, nil
	case "error":
		return nil, false, invalidMessage
	default:
		return nil, false, nil
	}
	if s.id == "" {
		return nil, false, invalidMessage
	}
	chunk := object{"id": s.id, "object": "chat.completion.chunk", "model": s.model, "created": s.created, "choices": []object{choice}}
	if tokens != nil {
		chunk["usage"] = tokens
	}
	b, err := json.Marshal(chunk)
	return b, false, err
}
