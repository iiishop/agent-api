package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/http"
	"time"
)

type leaseView struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Purpose   string   `json:"purpose"`
	Models    []string `json:"models"`
	Quota     int64    `json:"quota"`
	Used      int64    `json:"used_tokens"`
	Issued    int64    `json:"issued_at"`
	Expires   int64    `json:"expires_at"`
	Status    string   `json:"status"`
	Available bool     `json:"key_available"`
	Key       string   `json:"key,omitempty"`
	URL       string   `json:"api_url"`
}

func issueLease(db *sql.DB, w http.ResponseWriter, r *http.Request, box cipher.AEAD, now func() time.Time) {
	var in lease
	if !decode(w, r, &in) {
		fail(w, 400)
		return
	}
	if in.Name != "" {
		if in.Issue != "" || in.Limit != 0 || !valid(in.Purpose) {
			fail(w, 400)
			return
		}
		in.Issue, in.Limit = in.Name, in.Quota
	} else if in.Purpose != "" || in.Quota != 0 {
		fail(w, 400)
		return
	}
	if in.TTL == "" {
		in.TTL = "24h"
	}
	ttl, err := time.ParseDuration(in.TTL)
	if err != nil || ttl < time.Second || ttl%time.Second != 0 || ttl > 30*24*time.Hour || !valid(in.Issue) || in.Limit <= 0 {
		fail(w, 400)
		return
	}
	tx, err := db.Begin()
	if err != nil {
		fail(w, 500)
		return
	}
	defer tx.Rollback()
	if in.Models == nil && in.Name != "" {
		var raw string
		if tx.QueryRow(`SELECT json_group_array(model) FROM (SELECT DISTINCT m.value AS model FROM channels c,json_each(c.models) m WHERE c.disabled=0 ORDER BY model)`).Scan(&raw) != nil || json.Unmarshal([]byte(raw), &in.Models) != nil {
			fail(w, 500)
			return
		}
	}
	if !validModels(in.Models) {
		fail(w, 400)
		return
	}
	start := now().Truncate(time.Second)
	end := start.Add(ttl)
	v := leaseView{
		ID: rand.Text(), Name: in.Issue, Purpose: in.Purpose, Models: in.Models,
		Quota: in.Limit, Issued: start.Unix(), Expires: end.Unix(), Status: "active",
		Key: "lease_" + rand.Text(), Available: true, URL: "http://" + listener(r) + "/v1",
	}
	ids, _ := json.Marshal(v.Models)
	hash := digest(v.Key)
	sealed := box.Seal(nil, nil, []byte(v.Key), hash)
	_, err = tx.Exec(`INSERT INTO leases(id,key_hash,issue,purpose,models,quota,issued_at,expires_at,status,sealed)
 VALUES(?,?,?,?,?,?,?,?,'active',?)`, v.ID, hash, v.Name, v.Purpose, string(ids), v.Quota, start.UnixMilli(), end.UnixMilli(), sealed)
	if err != nil || tx.Commit() != nil {
		fail(w, 500)
		return
	}
	reply(w, 201, struct {
		leaseView
		End int64 `json:"expires_at_ms"`
	}{v, end.UnixMilli()})
}

func leaseStatus(status string, issued, expires, used, quota int64, held bool, now time.Time) string {
	switch {
	case status == "revoked":
		return status
	case expires <= now.UnixMilli():
		return "expired"
	case issued > now.UnixMilli():
		return "scheduled"
	case held:
		return "unresolved"
	case used >= quota:
		return "exhausted"
	default:
		return "active"
	}
}

func listLeases(db *sql.DB, w http.ResponseWriter, r *http.Request, box cipher.AEAD, now time.Time) {
	rows, err := db.Query(`SELECT l.id,l.issue,l.purpose,l.models,l.quota,l.issued_at,l.expires_at,l.status,l.key_hash,l.sealed,coalesce(sum(u.units),0),
 EXISTS(SELECT 1 FROM usage_logs WHERE lease_hash=l.key_hash AND ` + unresolvedUsage + `)
 FROM leases l LEFT JOIN usage_logs u ON l.key_hash=u.lease_hash GROUP BY l.key_hash ORDER BY l.issued_at DESC,l.id`)
	if err != nil {
		fail(w, 500)
		return
	}
	defer rows.Close()
	list := []leaseView{}
	for rows.Next() {
		var v leaseView
		var hash, sealed, models []byte
		var held bool
		if rows.Scan(&v.ID, &v.Name, &v.Purpose, &models, &v.Quota, &v.Issued, &v.Expires, &v.Status, &hash, &sealed, &v.Used, &held) != nil || json.Unmarshal(models, &v.Models) != nil {
			fail(w, 500)
			return
		}
		v.Status = leaseStatus(v.Status, v.Issued, v.Expires, v.Used, v.Quota, held, now)
		if v.Status == "active" {
			if key, err := box.Open(nil, nil, sealed, hash); err == nil {
				v.Key = string(key)
				v.Available = true
			}
		}
		if v.Status != "active" && r.URL.Query().Get("all") != "true" {
			continue
		}
		v.Issued /= 1000
		v.Expires /= 1000
		v.URL = "http://" + listener(r) + "/v1"
		list = append(list, v)
	}
	if rows.Err() != nil {
		fail(w, 500)
		return
	}
	reply(w, 200, list)
}

type selector struct {
	Key  string `json:"key,omitempty"`
	Name string `json:"name,omitempty"`
	ID   string `json:"id,omitempty"`
}

func revoke(db *sql.DB, w http.ResponseWriter, r *http.Request, now func() time.Time) {
	var in selector
	if !decode(w, r, &in) {
		fail(w, 400)
		return
	}
	var where string
	var value any
	switch {
	case in.Key != "" && in.Name == "" && in.ID == "":
		where, value = "key_hash=?", digest(in.Key)
	case in.Name != "" && in.Key == "" && in.ID == "":
		where, value = "issue=?", in.Name
	case in.ID != "" && in.Name == "" && in.Key == "":
		where, value = "id=?", in.ID
	default:
		fail(w, 400)
		return
	}
	tx, err := db.Begin()
	if err != nil {
		fail(w, 500)
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE leases SET status='revoked',sealed=NULL,
 revoked_at=CASE WHEN status='active' THEN ? ELSE revoked_at END WHERE `+where, now().Unix(), value)
	if err != nil {
		fail(w, 500)
		return
	}
	n, err := res.RowsAffected()
	if err != nil {
		fail(w, 500)
		return
	}
	if n == 0 {
		fail(w, 404)
		return
	}
	if n > 1 {
		fail(w, 409)
		return
	}
	if tx.Commit() != nil {
		fail(w, 500)
		return
	}
	reply(w, 200, map[string]string{"status": "revoked"})
}
func leaseRoutes(mux *http.ServeMux, db *sql.DB, admin string, now func() time.Time) {
	// Admin rotation only affects recovery. Authentication always uses key_hash.
	block, err := aes.NewCipher(digest("agent-api/lease/v2/" + admin))
	if err != nil {
		panic(err)
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		panic(err)
	}
	mux.HandleFunc("POST /admin/leases", func(w http.ResponseWriter, r *http.Request) { issueLease(db, w, r, box, now) })
	mux.HandleFunc("GET /admin/leases", func(w http.ResponseWriter, r *http.Request) { listLeases(db, w, r, box, now()) })
	mux.HandleFunc("POST /admin/leases/revoke", func(w http.ResponseWriter, r *http.Request) { revoke(db, w, r, now) })
}
