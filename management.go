package main

import (
	"context"
	"database/sql"
	"encoding/json"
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
	return channelURLError(r, base) != ""
}

func channelURLError(r *http.Request, base string) string {
	if base == "" {
		return ""
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "invalid_url"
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
		return "invalid_url"
	}
	if n != own {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return "self_url"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return "invalid_url"
	}
	for _, ip := range ips {
		if ip.IP.IsLoopback() || ip.IP.IsUnspecified() {
			return "self_url"
		}
	}
	return ""
}

// Zero means omitted for legacy CLI actions. An explicit null or zero is invalid.
type channelRevision int64

func (v *channelRevision) UnmarshalJSON(raw []byte) error {
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || n <= 0 {
		return strconv.ErrSyntax
	}
	*v = channelRevision(n)
	return nil
}

func checkChannel(w http.ResponseWriter, err error, current, expected channelRevision) bool {
	switch {
	case err == sql.ErrNoRows:
		fail(w, 404)
	case err != nil:
		fail(w, 500)
	case expected != 0 && expected != current:
		reply(w, 409, map[string]string{"error": "channel_changed"})
	default:
		return true
	}
	return false
}

func channelActions(mux *http.ServeMux, db *sql.DB) {
	mux.HandleFunc("GET /admin/settings", func(w http.ResponseWriter, r *http.Request) {
		var limit *int64
		if db.QueryRow("SELECT global_limit FROM settings WHERE id=1").Scan(&limit) != nil {
			fail(w, 500)
			return
		}
		reply(w, 200, map[string]*int64{"global_limit": limit})
	})
	mux.HandleFunc("POST /admin/settings", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Limit json.RawMessage `json:"global_limit"`
		}
		var limit *int64
		if !decode(w, r, &in) || json.Unmarshal(in.Limit, &limit) != nil || (limit != nil && *limit < 0) {
			fail(w, 400)
			return
		}
		if _, err := db.Exec("UPDATE settings SET global_limit=? WHERE id=1", limit); err != nil {
			fail(w, 500)
			return
		}
		reply(w, 200, in)
	})
	mux.HandleFunc("POST /admin/channels/{action}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name     string          `json:"name"`
			Revision channelRevision `json:"revision"`
		}
		action := r.PathValue("action")
		if !decode(w, r, &in) || !valid(in.Name) || (action == "delete" && in.Revision == 0) {
			fail(w, 400)
			return
		}
		var current channelRevision
		switch action {
		case "disable", "enable", "delete":
			tx, err := db.Begin()
			if err != nil {
				fail(w, 500)
				return
			}
			defer tx.Rollback()
			err = tx.QueryRow("SELECT revision FROM channels WHERE name=? AND deleted=0", in.Name).Scan(&current)
			if !checkChannel(w, err, current, in.Revision) {
				return
			}
			// Keep the FK target for settled and in-flight usage, but erase configuration.
			query := "UPDATE channels SET disabled=?"
			if action == "delete" {
				query += ",deleted=1,api_key='',base_url='',models='[]',quota=NULL"
			}
			err = tx.QueryRow(query+" WHERE name=? AND revision=? AND deleted=0 RETURNING revision", action != "enable", in.Name, current).Scan(&current)
			if !checkChannel(w, err, current, in.Revision) {
				return
			}
			if tx.Commit() != nil {
				fail(w, 500)
				return
			}
		case "probe":
			var d upstream
			err := db.QueryRow("SELECT revision,type,base_url,api_key FROM channels WHERE name=? AND deleted=0", in.Name).Scan(&current, &d.kind, &d.base, &d.key)
			if !checkChannel(w, err, current, in.Revision) {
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

// Raw fields distinguish omission (retain the stored value) from null (clear).
type channelChange struct {
	Revision channelRevision `json:"revision"`
	Name     string          `json:"name"`
	Kind     *string         `json:"type"`
	BaseURL  *string         `json:"base_url"`
	Models   *[]string       `json:"models"`
	Disabled *bool           `json:"disabled"`
	APIKey   json.RawMessage `json:"api_key"`
	Quota    json.RawMessage `json:"quota"`
}

func saveChannel(db *sql.DB, admin string, update bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in channelChange
		if !decode(w, r, &in) || !valid(in.Name) || update != (in.Revision != 0) {
			fail(w, 400)
			return
		}
		if in.BaseURL != nil {
			if reason := channelURLError(r, *in.BaseURL); reason != "" {
				reply(w, 400, map[string]string{"error": reason})
				return
			}
		}
		var replacement *string
		if in.APIKey != nil {
			if json.Unmarshal(in.APIKey, &replacement) != nil {
				fail(w, 400)
				return
			}
			if replacement != nil && *replacement == "" {
				in.APIKey = nil
			}
		}
		tx, err := db.Begin()
		if err != nil {
			fail(w, 500)
			return
		}
		defer tx.Rollback()
		var c channelInput
		c.Name = in.Name
		if update {
			var models []byte
			var current channelRevision
			err = tx.QueryRow("SELECT revision,models,disabled,type,base_url,api_key,quota FROM channels WHERE name=? AND deleted=0", in.Name).Scan(&current, &models, &c.Disabled, &c.Kind, &c.BaseURL, &c.APIKey, &c.Quota)
			if !checkChannel(w, err, current, in.Revision) {
				return
			}
			if json.Unmarshal(models, &c.Models) != nil {
				fail(w, 500)
				return
			}
		}
		if in.Kind != nil {
			c.Kind = *in.Kind
		}
		if in.Models != nil {
			c.Models = *in.Models
		}
		if in.Disabled != nil {
			c.Disabled = *in.Disabled
		}
		if in.Quota != nil && json.Unmarshal(in.Quota, &c.Quota) != nil {
			fail(w, 400)
			return
		}
		if in.BaseURL != nil {
			// Do not silently forward a stored credential to a different endpoint.
			if c.APIKey != "" && in.APIKey == nil && strings.TrimRight(*in.BaseURL, "/") != c.BaseURL {
				reply(w, 400, map[string]string{"error": "api_key_required"})
				return
			}
			c.BaseURL = *in.BaseURL
		}
		if in.APIKey != nil {
			c.APIKey = ""
			if replacement != nil {
				c.APIKey = *replacement
			}
		}
		if c.APIKey != "" {
			var issued bool
			if tx.QueryRow("SELECT EXISTS(SELECT 1 FROM leases WHERE key_hash=?)", digest(c.APIKey)).Scan(&issued) != nil {
				fail(w, 500)
				return
			}
			if issued || c.APIKey == admin || strings.HasPrefix(c.APIKey, "lease_") {
				reply(w, 400, map[string]string{"error": "self_key"})
				return
			}
		}
		if !c.validate() {
			fail(w, 400)
			return
		}
		ids, _ := json.Marshal(c.Models)
		args := []any{string(ids), c.Disabled, c.Kind, c.BaseURL, c.APIKey, c.Quota, c.Name}
		status := 201
		query := `INSERT INTO channels(models,disabled,type,base_url,api_key,quota,name) VALUES(?,?,?,?,?,?,?)
 ON CONFLICT(name) DO UPDATE SET models=excluded.models,disabled=excluded.disabled,type=excluded.type,
 base_url=excluded.base_url,api_key=excluded.api_key,quota=excluded.quota,deleted=0,revision=channels.revision+1 WHERE channels.deleted=1`
		if update {
			status = 200
			query = "UPDATE channels SET models=?,disabled=?,type=?,base_url=?,api_key=?,quota=?,revision=revision+1 WHERE name=? AND deleted=0 AND revision=?"
			args = append(args, in.Revision)
		}
		var revision int64
		err = tx.QueryRow(query+" RETURNING revision", args...).Scan(&revision)
		if err == sql.ErrNoRows {
			fail(w, 409)
			return
		}
		if err != nil {
			fail(w, 500)
			return
		}
		if tx.Commit() != nil {
			fail(w, 500)
			return
		}
		reply(w, status, channelInfo{c.channel, c.APIKey != "", revision})
	}
}
