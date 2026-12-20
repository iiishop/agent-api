package main

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Only project non-secret lease fields. All public timestamps are Unix seconds.
type auditLease struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
	Quota   int64  `json:"quota"`
	Used    int64  `json:"used_tokens"`
	Issued  int64  `json:"issued_at"`
	Expires int64  `json:"expires_at"`
	Revoked *int64 `json:"revoked_at"`
	Status  string `json:"status"`
}

type keyUsage struct {
	ID   string `json:"key_id"`
	Name string `json:"name"`
	meter
}

type modelUsage struct {
	Model string `json:"model"`
	meter
}

type auditDay struct {
	Day string `json:"day"`
	meter
	Keys   []keyUsage   `json:"keys,omitempty"`
	Models []modelUsage `json:"models"`
}

type auditReport struct {
	Today      string       `json:"today"`
	TodayUsage meter        `json:"today_usage"`
	Total      meter        `json:"total"`
	Days       []auditDay   `json:"days"`
	Models     []modelUsage `json:"models"`
	Lease      *auditLease  `json:"lease,omitempty"`
}

func (m *meter) add(v meter) {
	m.Input += v.Input
	m.Output += v.Output
	m.Read += v.Read
	m.Write += v.Write
	// Total-only responses and legacy rows have no inferred breakdown.
	m.Total += v.Total
}

func auditHandler(db *sql.DB, now func() time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		q, err := url.ParseQuery(r.URL.RawQuery)
		id := q.Get("key_id")
		if err != nil || len(q) > 0 && (len(q) != 1 || len(q["key_id"]) != 1 || !valid(id)) {
			fail(w, 400)
			return
		}
		report, err := readAudit(r.Context(), db, id, now())
		if err != nil {
			fail(w, 500)
			return
		}
		if id != "" && report.Lease == nil {
			fail(w, 404)
			return
		}
		reply(w, 200, report)
	}
}

// Read a single SQLite snapshot. A left join preserves unused leases and
// grouping before scanning keeps the response independent of request count.
func readAudit(ctx context.Context, db *sql.DB, id string, now time.Time) (auditReport, error) {
	report := auditReport{Today: now.UTC().Format(time.DateOnly), Days: []auditDay{}, Models: []modelUsage{}}
	where := "WHERE u.id IS NOT NULL"
	var args []any
	if id != "" {
		where = "WHERE l.id=?"
		args = append(args, id)
	}
	rows, err := db.QueryContext(ctx, `SELECT l.id,l.issue,l.purpose,l.quota,l.issued_at,l.expires_at,l.revoked_at,l.status,
 date(coalesce(u.created_at,0),'unixepoch') AS day,u.model,
 coalesce(sum(u.input_tokens),0),coalesce(sum(u.output_tokens),0),
 coalesce(sum(u.cache_read_tokens),0),coalesce(sum(u.cache_write_tokens),0),coalesce(sum(u.units),0),
 coalesce(max(u.held),0)
 FROM leases l LEFT JOIN (SELECT *, `+unresolvedUsage+` AS held FROM usage_logs) u ON u.lease_hash=l.key_hash `+where+`
 GROUP BY day,l.id,u.model ORDER BY day,l.id,u.model`, args...)
	if err != nil {
		return report, err
	}
	defer rows.Close()
	var held bool
	var d *auditDay
	var daily map[string]int
	models := map[string]int{}
	for rows.Next() {
		var l auditLease
		var day string
		var model sql.NullString
		var m meter
		var unresolved bool
		if err := rows.Scan(&l.ID, &l.Name, &l.Purpose, &l.Quota, &l.Issued, &l.Expires, &l.Revoked, &l.Status,
			&day, &model, &m.Input, &m.Output, &m.Read, &m.Write, &m.Total, &unresolved); err != nil {
			return report, err
		}
		if id != "" {
			report.Lease = &l
			held = held || unresolved
		}
		if !model.Valid {
			continue
		}
		if d == nil || d.Day != day {
			report.Days = append(report.Days, auditDay{Day: day})
			d = &report.Days[len(report.Days)-1]
			daily = map[string]int{}
		}
		report.Total.add(m)
		d.add(m)
		if d.Day == report.Today {
			report.TodayUsage.add(m)
		}
		if id == "" {
			if len(d.Keys) == 0 || d.Keys[len(d.Keys)-1].ID != l.ID {
				d.Keys = append(d.Keys, keyUsage{ID: l.ID, Name: l.Name})
			}
			d.Keys[len(d.Keys)-1].add(m)
		}
		addModel(&report.Models, models, model.String, m)
		addModel(&d.Models, daily, model.String, m)
	}
	if err := rows.Err(); err != nil {
		return report, err
	}
	if l := report.Lease; l != nil {
		l.Used = report.Total.Total
		l.Status = leaseStatus(l.Status, l.Issued, l.Expires, l.Used, l.Quota, held, now)
		l.Issued /= 1000
		l.Expires /= 1000
	}
	byModel := func(a, b modelUsage) int { return strings.Compare(a.Model, b.Model) }
	slices.SortFunc(report.Models, byModel)
	for _, day := range report.Days {
		slices.SortFunc(day.Models, byModel)
	}
	return report, nil
}

func addModel(list *[]modelUsage, index map[string]int, name string, m meter) {
	i, ok := index[name]
	if !ok {
		i = len(*list)
		index[name] = i
		*list = append(*list, modelUsage{Model: name})
	}
	(*list)[i].add(m)
}
