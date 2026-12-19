package main

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int) {
	reply(w, status, map[string]string{"error": http.StatusText(status)})
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}
func bearer(r *http.Request) string {
	scheme, key, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || len(r.Header.Values("Authorization")) != 1 {
		return ""
	}
	return key
}

func routes(db *sql.DB, admin, dist string, now func() time.Time) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]string{"status": "ok"})
	})
	agent := func(w http.ResponseWriter, r *http.Request) {
		key := bearer(r)
		if key == "" || key == admin {
			fail(w, 401)
			return
		}
		var chat chatRequest
		if r.Method == "POST" && !chat.read(w, r) {
			fail(w, 400)
			return
		}
		list, dest, err := allowed(db, key, now(), chat.model)
		if err == sql.ErrNoRows {
			fail(w, 401)
			return
		}
		if err != nil {
			fail(w, 500)
			return
		}
		if r.Method == "POST" {
			if dest.base == "" {
				fail(w, 403)
				return
			}
			chat.forward(w, r, dest)
			return
		}
		reply(w, 200, struct {
			Object string  `json:"object"`
			Data   []model `json:"data"`
		}{"list", list})
	}
	mux.HandleFunc("GET /v1/models", agent)
	mux.HandleFunc("POST /v1/chat/completions", agent)
	manage := http.NewServeMux()
	mux.Handle("/admin/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if admin == "" || subtle.ConstantTimeCompare([]byte(bearer(r)), []byte(admin)) != 1 {
			fail(w, 401)
			return
		}
		manage.ServeHTTP(w, r)
	}))
	manage.HandleFunc("POST /admin/channels", func(w http.ResponseWriter, r *http.Request) {
		var c channelInput
		if !decode(w, r, &c) || !c.validate() || c.APIKey == admin || strings.HasPrefix(c.APIKey, "lease_") {
			fail(w, 400)
			return
		}
		ids, _ := json.Marshal(c.Models)
		_, err := db.Exec("INSERT INTO channels(name,models,disabled,type,base_url,api_key) VALUES(?,?,?,?,?,?)", c.Name, string(ids), c.Disabled, c.Kind, c.BaseURL, c.APIKey)
		if duplicate(err) {
			fail(w, 409)
			return
		}
		if err != nil {
			fail(w, 500)
			return
		}
		reply(w, 201, channelInfo{c.channel, c.APIKey != ""})
	})
	manage.HandleFunc("GET /admin/channels", func(w http.ResponseWriter, r *http.Request) {
		rows, err := db.Query("SELECT name,models,disabled,type,base_url,api_key<>'' FROM channels ORDER BY name")
		if err != nil {
			fail(w, 500)
			return
		}
		defer rows.Close()
		list := []channelInfo{}
		for rows.Next() {
			var c channelInfo
			var raw []byte
			if rows.Scan(&c.Name, &raw, &c.Disabled, &c.Kind, &c.BaseURL, &c.HasAPIKey) != nil || json.Unmarshal(raw, &c.Models) != nil {
				fail(w, 500)
				return
			}
			list = append(list, c)
		}
		if rows.Err() != nil {
			fail(w, 500)
			return
		}
		reply(w, 200, list)
	})
	manage.HandleFunc("POST /admin/leases", func(w http.ResponseWriter, r *http.Request) {
		var l lease
		if !decode(w, r, &l) || !valid(l.Issue) || !validModels(l.Models) || l.Limit <= 0 {
			fail(w, 400)
			return
		}
		ttl, err := time.ParseDuration(l.TTL)
		if err != nil || ttl < time.Second {
			fail(w, 400)
			return
		}
		key := "lease_" + rand.Text()
		ids, _ := json.Marshal(l.Models)
		start := now()
		end := start.Add(ttl).UnixMilli()
		_, err = db.Exec(`INSERT INTO leases(key_hash,issue,models,quota,issued_at,expires_at,status)
 VALUES(?,?,?,?,?,?,'active')`, digest(key), l.Issue, string(ids), l.Limit, start.UnixMilli(), end)
		if err != nil {
			fail(w, 500)
			return
		}
		reply(w, 201, map[string]any{"key": key, "expires_at_ms": end})
	})
	manage.HandleFunc("POST /admin/leases/revoke", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key string `json:"key"`
		}
		if !decode(w, r, &in) || in.Key == "" {
			fail(w, 400)
			return
		}
		res, err := db.Exec("UPDATE leases SET status='revoked' WHERE key_hash=?", digest(in.Key))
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
		reply(w, 200, map[string]string{"status": "revoked"})
	})
	if dist != "" {
		static := func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/")
			if path == "" {
				path = "index.html"
			}
			if path != "index.html" && !strings.HasPrefix(path, "assets/") {
				http.NotFound(w, r)
				return
			}
			f, err := os.OpenInRoot(dist, path)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil || !info.Mode().IsRegular() {
				http.NotFound(w, r)
				return
			}
			http.ServeContent(w, r, path, info.ModTime(), f)
		}
		mux.HandleFunc("GET /{$}", static)
		mux.HandleFunc("GET /index.html", static)
		mux.HandleFunc("GET /assets/", static)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}
