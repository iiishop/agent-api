package main

import (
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
		if r.Method == "POST" {
			var a attempt
			d, code := a.reserve(db, key, chat.model, now)
			if code != 0 {
				fail(w, code)
				return
			}
			defer a.finish(db, r, time.Now())
			chat.forward(w, r, d, &a)
			return
		}
		list, _, err := allowed(db, key, now(), "")
		if err == sql.ErrNoRows {
			fail(w, 401)
			return
		}
		if err != nil {
			fail(w, 500)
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
		if !decode(w, r, &c) || !c.validate() || selfURL(r, c.BaseURL) || c.APIKey == admin || strings.HasPrefix(c.APIKey, "lease_") {
			fail(w, 400)
			return
		}
		if c.APIKey != "" {
			var issued bool
			if db.QueryRow("SELECT EXISTS(SELECT 1 FROM leases WHERE key_hash=?)", digest(c.APIKey)).Scan(&issued) != nil {
				fail(w, 500)
				return
			}
			if issued {
				fail(w, 400)
				return
			}
		}
		ids, _ := json.Marshal(c.Models)
		_, err := db.Exec("INSERT INTO channels(name,models,disabled,type,base_url,api_key,quota) VALUES(?,?,?,?,?,?,?)", c.Name, string(ids), c.Disabled, c.Kind, c.BaseURL, c.APIKey, c.Quota)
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
		rows, err := db.Query("SELECT name,models,disabled,type,base_url,api_key<>'',quota FROM channels ORDER BY name")
		if err != nil {
			fail(w, 500)
			return
		}
		defer rows.Close()
		list := []channelInfo{}
		for rows.Next() {
			var c channelInfo
			var raw []byte
			if rows.Scan(&c.Name, &raw, &c.Disabled, &c.Kind, &c.BaseURL, &c.HasAPIKey, &c.Quota) != nil || json.Unmarshal(raw, &c.Models) != nil {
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
	leaseRoutes(manage, db, admin, now)
	channelActions(manage, db)
	manage.HandleFunc("GET /admin/usage", func(w http.ResponseWriter, r *http.Request) { usageReport(db, w, r) })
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
