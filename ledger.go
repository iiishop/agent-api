package main

import (
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"time"
)

// Usage is cumulative, including Anthropic message_start + message_delta.
// Keep the largest snapshot per counter, never sum repeated stream events.
type meter struct {
	Input  int64 `json:"input_tokens"`
	Output int64 `json:"output_tokens"`
	Read   int64 `json:"cache_read_tokens"`
	Write  int64 `json:"cache_write_tokens"`
	Total  int64 `json:"total_tokens"`
}

func (a *attempt) observe(data []byte) {
	m := &a.meter
	var event struct {
		Type    string
		Usage   json.RawMessage
		Message struct{ Usage json.RawMessage }
	}
	if json.Unmarshal(data, &event) != nil {
		return
	}
	for _, raw := range []json.RawMessage{event.Message.Usage, event.Usage} {
		if len(raw) == 0 {
			continue
		}
		var u struct {
			meter
			Prompt     int64 `json:"prompt_tokens"`
			Completion int64 `json:"completion_tokens"`
			Creation   int64 `json:"cache_creation_input_tokens"`
			Cached     int64 `json:"cache_read_input_tokens"`
			Details    struct {
				Cached int64 `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		}
		if json.Unmarshal(raw, &u) != nil {
			continue
		}
		// Anthropic starts with provisional counters. Only a later
		// message_delta reports cumulative output for this stream.
		var fields map[string]*json.RawMessage
		if json.Unmarshal(raw, &fields) != nil {
			continue
		}
		input := fields["prompt_tokens"] != nil || fields["input_tokens"] != nil
		output := fields["completion_tokens"] != nil || fields["output_tokens"] != nil
		if event.Type == "message_start" {
			a.startedWithInput = input
		} else if u.Total > 0 || output && (input || event.Type == "message_delta" && a.startedWithInput) {
			a.measured = true
		}
		m.Read = max(m.Read, u.Read, u.Cached, u.Details.Cached)
		m.Write = max(m.Write, u.Write, u.Creation)
		m.Input = max(m.Input, u.Input, max(0, u.Prompt)-m.Read)
		m.Output = max(m.Output, u.Output, u.Completion)
		m.Total = max(m.Total, u.Total, m.Input+m.Output+m.Read+m.Write)
	}
}

type attempt struct {
	meter
	id               int64
	status           string
	accepted         bool
	measured         bool
	startedWithInput bool
}

// Include zero-unit disconnections recorded by earlier v2 servers.
const unresolvedUsage = `(status IN ('no_usage','partial_usage','interrupted') OR (status='disconnected' AND units=0))`

const reservedUsage = `(status='pending' OR ` + unresolvedUsage + `)`

// BEGIN IMMEDIATE serializes the check and reservation across processes.
// Until the supplier reports usage, one call owns the remaining budget
// of every limited scope it touches. No DB lock is held over the network.
func (a *attempt) reserve(db *sql.DB, key, model string, now func() time.Time) (upstream, int) {
	tx, err := db.Begin()
	if err != nil {
		return upstream{}, 500
	}
	defer tx.Rollback()
	start := now()
	_, d, _, err := allowed(tx, key, start, model)
	if err == sql.ErrNoRows {
		return d, 401
	}
	if err != nil {
		return d, 500
	}
	if d.base == "" {
		return d, 403
	}
	hash := digest(key)
	var blocked bool
	err = tx.QueryRow(`SELECT
 EXISTS(SELECT 1 FROM usage_logs WHERE `+reservedUsage+` AND
 (lease_hash=l.key_hash OR (c.quota IS NOT NULL AND channel=c.name) OR s.global_limit IS NOT NULL))
 OR l.quota <= (SELECT coalesce(sum(units),0) FROM usage_logs WHERE lease_hash=l.key_hash)
 OR (c.quota IS NOT NULL AND c.quota <= (SELECT coalesce(sum(units),0) FROM usage_logs WHERE channel=c.name))
 OR (s.global_limit IS NOT NULL AND s.global_limit <= (SELECT coalesce(sum(units),0) FROM usage_logs))
 FROM leases l,channels c,settings s WHERE l.key_hash=? AND c.name=? AND s.id=1`, hash, d.name).Scan(&blocked)
	if err != nil {
		return d, 500
	}
	if blocked {
		return d, 429
	}
	res, err := tx.Exec(`INSERT INTO usage_logs(lease_hash,channel,model,units,created_at,status) VALUES(?,?,?,0,?,'pending')`, hash, d.name, model, start.Unix())
	if err != nil {
		return d, 500
	}
	a.id, err = res.LastInsertId()
	if err != nil || tx.Commit() != nil {
		return d, 500
	}
	a.status = "failed"
	return d, 0
}

func (a *attempt) finish(db *sql.DB, r *http.Request, start time.Time) {
	// Preserve provisional counters, but release the reservation only
	// when the provider reports complete usage or rejects the request.
	if a.accepted {
		switch {
		case !a.measured && a.Total > 0:
			a.status = "partial_usage"
		case r.Context().Err() != nil || a.status == "disconnected":
			a.status = "disconnected"
		case a.Total == 0 && a.status == "ok":
			a.status = "no_usage"
		case a.Total == 0:
			a.status = "interrupted"
		}
	}
	_, err := db.Exec(`UPDATE usage_logs SET status=?,duration_ms=?,units=?,input_tokens=?,output_tokens=?,cache_read_tokens=?,cache_write_tokens=? WHERE id=? AND status='pending'`, a.status, time.Since(start).Milliseconds(), a.Total, a.Input, a.Output, a.Read, a.Write, a.id)
	if err != nil {
		log.Printf("usage settlement failed for row %d, check pending reservations", a.id)
	}
}

func usageReport(db *sql.DB, w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	group := q.Get("group")
	var projection, by string
	switch group {
	case "", "day":
		projection = "date(u.created_at,'unixepoch') AS day"
		by = "day"
	case "key":
		projection = "l.id AS key_id,l.issue AS name"
		by = "key_id"
	case "model":
		projection = "u.model"
		by = "model"
	case "logs":
		projection = "u.id,l.id AS key_id,l.issue AS name,u.channel,u.model,u.created_at,u.duration_ms,u.status"
		by = "u.id"
	default:
		fail(w, 400)
		return
	}
	rows, err := db.Query(`SELECT `+projection+`,count(*) AS calls,sum(input_tokens) AS input_tokens,sum(output_tokens) AS output_tokens,sum(cache_read_tokens) AS cache_read_tokens,sum(cache_write_tokens) AS cache_write_tokens,sum(units) AS total_tokens
 FROM usage_logs u JOIN leases l ON l.key_hash=u.lease_hash WHERE (?='' OR l.id=?) GROUP BY `+by+` ORDER BY `+by, q.Get("key_id"), q.Get("key_id"))
	if err != nil {
		fail(w, 500)
		return
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		fail(w, 500)
		return
	}
	result := []map[string]any{}
	values := make([]any, len(names))
	targets := make([]any, len(names))
	for i := range names {
		targets[i] = &values[i]
	}
	for rows.Next() {
		if rows.Scan(targets...) != nil {
			fail(w, 500)
			return
		}
		row := map[string]any{}
		for i, n := range names {
			row[n] = values[i]
		}
		result = append(result, row)
	}
	if rows.Err() != nil {
		fail(w, 500)
		return
	}
	reply(w, 200, result)
}
