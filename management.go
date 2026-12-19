package main

import (
	"context"
	"database/sql"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Never use the caller-controlled Host header to identify the listener.
func listener(r *http.Request) string {
	if addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		return addr.String()
	}
	return defaultAddr
}
func selfURL(r *http.Request, base string) bool {
	if base == "" {
		return false
	}
	u, err := url.Parse(base)
	if err != nil {
		return true
	}
	_, port, _ := net.SplitHostPort(listener(r))
	own, _ := strconv.Atoi(port)
	p := u.Port()
	if p == "" {
		p = "80"
		if u.Scheme == "https" {
			p = "443"
		}
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return true
	}
	if n != own {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return true
	}
	for _, ip := range ips {
		if ip.IP.IsLoopback() || ip.IP.IsUnspecified() {
			return true
		}
	}
	return false
}

func channelActions(mux *http.ServeMux, db *sql.DB) {
	mux.HandleFunc("POST /admin/settings", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Limit *int64 `json:"global_limit"`
		}
		if !decode(w, r, &in) || in.Limit == nil || *in.Limit < 0 {
			fail(w, 400)
			return
		}
		if _, err := db.Exec("UPDATE settings SET global_limit=? WHERE id=1", *in.Limit); err != nil {
			fail(w, 500)
			return
		}
		reply(w, 200, in)
	})
	mux.HandleFunc("POST /admin/channels/{action}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name string `json:"name"`
		}
		if !decode(w, r, &in) || !valid(in.Name) {
			fail(w, 400)
			return
		}
		action := r.PathValue("action")
		switch action {
		case "disable", "enable":
			res, err := db.Exec("UPDATE channels SET disabled=? WHERE name=?", action == "disable", in.Name)
			if err != nil {
				fail(w, 500)
				return
			}
			if n, _ := res.RowsAffected(); n == 0 {
				fail(w, 404)
				return
			}
		case "probe":
			var d upstream
			err := db.QueryRow("SELECT type,base_url,api_key FROM channels WHERE name=?", in.Name).Scan(&d.kind, &d.base, &d.key)
			if err == sql.ErrNoRows {
				fail(w, 404)
				return
			}
			if err != nil {
				fail(w, 500)
				return
			}
			if d.base == "" || selfURL(r, d.base) {
				fail(w, 400)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimSuffix(d.base, "/v1")+"/v1/models", nil)
			if err != nil {
				fail(w, 400)
				return
			}
			d.authorize(req)
			resp, err := upstreamClient.Do(req)
			if err != nil {
				fail(w, 502)
				return
			}
			resp.Body.Close()
			if resp.StatusCode/100 != 2 {
				fail(w, 502)
				return
			}
		default:
			fail(w, 404)
			return
		}
		reply(w, 200, map[string]string{"name": in.Name, "action": action, "status": "ok"})
	})
}
