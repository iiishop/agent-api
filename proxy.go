package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const maxPayload = 32 << 20

type chatRequest struct {
	body   []byte
	model  string
	stream bool
}

// Reject ambiguous routing fields before forwarding the original JSON.
func (c *chatRequest) read(w http.ResponseWriter, r *http.Request) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPayload))
	if err != nil || !json.Valid(body) {
		return false
	}
	c.body = body
	d := json.NewDecoder(bytes.NewReader(body))
	if tok, _ := d.Token(); tok != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		tok, _ := d.Token()
		key := tok.(string)
		lower := strings.ToLower(key)
		if seen[lower] {
			return false
		}
		seen[lower] = true
		var value any = new(json.RawMessage)
		switch lower {
		case "model":
			if key != lower {
				return false
			}
			value = &c.model
		case "stream":
			if key != lower {
				return false
			}
			value = &c.stream
		}
		if d.Decode(value) != nil {
			return false
		}
	}
	return valid(c.model)
}

// Recheck the actual peer before any headers are written, even if DNS
// changed after import. Server request contexts carry LocalAddrContextKey.
func dialUpstream(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	local, ok := ctx.Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if ok && conn.RemoteAddr().String() == local.String() {
		conn.Close()
		return nil, errors.New("self upstream")
	}
	return conn, nil
}

var upstreamClient = &http.Client{
	Timeout:       5 * time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport:     &http.Transport{DialContext: dialUpstream, ResponseHeaderTimeout: time.Minute, IdleConnTimeout: time.Minute},
}

func (d upstream) endpoint(path string) string {
	base := strings.TrimRight(d.base, "/")
	return strings.TrimSuffix(base, "/v1") + "/v1" + path
}

func (c chatRequest) forward(w http.ResponseWriter, r *http.Request, d upstream, a *attempt) {
	path := "/chat/completions"
	anthropic := d.kind == "anthropic"
	if anthropic {
		path = "/messages"
		body, err := messagesRequest(c.body)
		if err != nil {
			a.status = "invalid_request"
			fail(w, 400)
			return
		}
		c.body = body
	}
	req, err := http.NewRequestWithContext(r.Context(), "POST", d.endpoint(path), bytes.NewReader(c.body))
	if err != nil {
		fail(w, 502)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if c.stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	if selfURL(r, d.base) {
		fail(w, 502)
		return
	}
	d.authorize(req)
	resp, err := upstreamClient.Do(req)
	if err != nil {
		fail(w, 502)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 && resp.StatusCode <= 599 {
		a.status = "upstream_" + strconv.Itoa(resp.StatusCode)
		fail(w, resp.StatusCode)
		return
	}
	if resp.StatusCode/100 != 2 {
		fail(w, 502)
		return
	}
	a.accepted = true
	if c.stream {
		c.relay(w, resp.Body, d, a)
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPayload+1))
	if err != nil || len(data) > maxPayload || !safeJSON(data, d.key) {
		fail(w, 502)
		return
	}
	a.observe(data)
	if anthropic {
		data, err = completion(data, c.model)
		if err != nil || !safeJSON(data, d.key) {
			fail(w, 502)
			return
		}
	}
	if !newStreamGuard(d.key).safe(string(data)) {
		fail(w, 502)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if _, err := w.Write(data); err == nil {
		a.status = "ok"
	} else {
		a.status = "disconnected"
	}
}

// A successful HTTP status can still carry an upstream error or echo
// credentials. Check both raw bytes and JSON-escaped strings.
func safeJSON(data []byte, key string) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(data, &obj) != nil || obj == nil || obj["error"] != nil {
		return false
	}
	if key == "" {
		return true
	}
	if bytes.Contains(data, []byte(key)) {
		return false
	}
	if bytes.ContainsRune(data, '\\') {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		for {
			tok, err := dec.Token()
			if err != nil {
				return err == io.EOF
			}
			if s, ok := tok.(string); ok && strings.Contains(s, key) {
				return false
			}
		}
	}
	return true
}

func (c chatRequest) relay(w http.ResponseWriter, body io.Reader, d upstream, a *attempt) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), maxPayload)
	var event []string
	size := 0
	started := false
	guard := newStreamGuard(d.key)
	state := messageStream{model: c.model, created: time.Now().Unix()}
	send := func(data string) bool {
		if !started {
			w.Header().Set("Content-Type", "text/event-stream")
			started = true
		}
		_, err := fmt.Fprintf(w, "data: %s\n\n", data)
		return err == nil && http.NewResponseController(w).Flush() == nil
	}
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data:") {
			size += len(line)
			if size > maxPayload {
				break
			}
			event = append(event, strings.TrimPrefix(line[5:], " "))
		}
		if line != "" || len(event) == 0 {
			continue
		}
		data := strings.Join(event, "\n")
		event = nil
		size = 0
		if d.kind != "anthropic" && data == "[DONE]" {
			if send(data) {
				a.status = "ok"
			}
			return
		}
		if !safeJSON([]byte(data), d.key) {
			break
		}
		a.observe([]byte(data))
		if d.kind == "anthropic" {
			chunk, done, err := state.convert([]byte(data))
			if err != nil {
				break
			}
			if done {
				if send("[DONE]") {
					a.status = "ok"
				}
				return
			}
			if chunk == nil {
				continue
			}
			if !safeJSON(chunk, d.key) {
				break
			}
			data = string(chunk)
		}
		if !guard.safe(data) {
			break
		}
		if d.kind != "anthropic" {
			data = strings.ReplaceAll(data, "\n", "\ndata: ")
		}
		if !send(data) {
			return
		}
	}
	if !started {
		fail(w, 502)
		return
	}
	send(`{"error":{"message":"Bad Gateway","type":"upstream_error"}}`)
}

func (d upstream) authorize(req *http.Request) {
	if d.kind == "anthropic" {
		req.Header.Set("Anthropic-Version", "2023-06-01")
		if d.key != "" {
			req.Header.Set("X-Api-Key", d.key)
		}
	} else if d.key != "" {
		req.Header.Set("Authorization", "Bearer "+d.key)
	}
}
