package main

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `

CREATE TABLE IF NOT EXISTS channels(
 name TEXT PRIMARY KEY NOT NULL,
 models TEXT NOT NULL CHECK(json_valid(models)),
 disabled INTEGER NOT NULL DEFAULT 0 CHECK(disabled IN (0,1))
);
CREATE TABLE IF NOT EXISTS leases(
 key_hash BLOB PRIMARY KEY NOT NULL,
 issue TEXT NOT NULL,
 models TEXT NOT NULL CHECK(json_valid(models)),
 quota INTEGER NOT NULL CHECK(quota>0),
 issued_at INTEGER NOT NULL,
 expires_at INTEGER NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('active','revoked'))
);
CREATE INDEX IF NOT EXISTS leases_issue ON leases(issue);
CREATE TABLE IF NOT EXISTS usage_logs(
 id INTEGER PRIMARY KEY,
 lease_hash BLOB NOT NULL REFERENCES leases(key_hash),
 channel TEXT NOT NULL REFERENCES channels(name),
 model TEXT NOT NULL,
 units INTEGER NOT NULL CHECK(units>=0),
 created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS settings(
 id INTEGER PRIMARY KEY CHECK(id=1),
 global_limit INTEGER CHECK(global_limit>=0)
);
INSERT OR IGNORE INTO settings(id) VALUES(1);`

func openStore(path string) (*sql.DB, error) {
	if path == "" {
		return nil, errors.New("missing database path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// SQLite may otherwise create a database readable by other local users.
	file, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0077 != 0 {
		err = file.Chmod(0600)
	}
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return nil, errors.Join(err, closeErr)
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "_txlock=immediate&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// The original schema has no user_version. Serialize inspection and DDL
// with startup in other processes, and keep existing channel rows inert.
func migrate(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schema); err != nil {
		return err
	}

	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == 0 {
		if _, err := tx.Exec(`ALTER TABLE channels ADD COLUMN type TEXT NOT NULL DEFAULT 'openai';
 ALTER TABLE channels ADD COLUMN base_url TEXT NOT NULL DEFAULT '';
 ALTER TABLE channels ADD COLUMN api_key TEXT NOT NULL DEFAULT '';
 PRAGMA user_version=1;`); err != nil {
			return err
		}
	}
	if version <= 1 && version >= 0 {
		_, err = tx.Exec(`ALTER TABLE channels ADD COLUMN quota INTEGER CHECK(quota>=0);
 ALTER TABLE leases ADD COLUMN id TEXT;
 ALTER TABLE leases ADD COLUMN purpose TEXT NOT NULL DEFAULT '';
 ALTER TABLE leases ADD COLUMN sealed BLOB;
 UPDATE leases SET id=lower(hex(randomblob(16)));
 CREATE UNIQUE INDEX leases_id ON leases(id);
 ALTER TABLE usage_logs ADD COLUMN status TEXT NOT NULL DEFAULT 'legacy';
 ALTER TABLE usage_logs ADD COLUMN duration_ms INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE usage_logs ADD COLUMN input_tokens INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE usage_logs ADD COLUMN output_tokens INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE usage_logs ADD COLUMN cache_read_tokens INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE usage_logs ADD COLUMN cache_write_tokens INTEGER NOT NULL DEFAULT 0;
 CREATE INDEX usage_key ON usage_logs(lease_hash);
 CREATE INDEX usage_channel ON usage_logs(channel);
 PRAGMA user_version=2;`)
		if err != nil {
			return err
		}
	}
	if version >= 0 && version <= 2 {
		if _, err := tx.Exec(`ALTER TABLE channels ADD COLUMN deleted INTEGER NOT NULL DEFAULT 0 CHECK(deleted IN (0,1) AND (deleted=0 OR disabled=1));
 PRAGMA user_version=3;`); err != nil {
			return err
		}
	}
	if version >= 0 && version <= 3 {
		if _, err := tx.Exec(`ALTER TABLE channels ADD COLUMN revision INTEGER NOT NULL DEFAULT 1;
 PRAGMA user_version=4;`); err != nil {
			return err
		}
	}
	if version >= 0 && version <= 4 {
		if _, err := tx.Exec(`ALTER TABLE leases ADD COLUMN revoked_at INTEGER;
 PRAGMA user_version=5;`); err != nil {
			return err
		}
	} else if version != 5 {
		return errors.New("unknown database version")
	}
	if _, err := tx.Exec("CREATE INDEX IF NOT EXISTS usage_reserved ON usage_logs(lease_hash,channel) WHERE " + reservedUsage); err != nil {
		return err
	}
	return tx.Commit()
}

type channel struct {
	Quota    *int64   `json:"quota,omitempty"`
	Kind     string   `json:"type"`
	BaseURL  string   `json:"base_url"`
	Name     string   `json:"name"`
	Models   []string `json:"models"`
	Disabled bool     `json:"disabled"`
}
type lease struct {
	Name    string   `json:"name"`
	Purpose string   `json:"purpose"`
	Quota   int64    `json:"quota"`
	Issue   string   `json:"issue"`
	Models  []string `json:"models"`
	Limit   int64    `json:"limit"`
	TTL     string   `json:"ttl"`
}

func valid(s string) bool { return s != "" && strings.TrimSpace(s) == s && len(s) <= 256 }
func validModels(ids []string) bool {
	for _, id := range ids {
		if !valid(id) {
			return false
		}
	}
	return len(ids) > 0
}

func digest(key string) []byte { sum := sha256.Sum256([]byte(key)); return sum[:] }

type model struct {
	ID     string `json:"id"`
	Object string `json:"object"`
}

type channelInput struct {
	channel
	APIKey string `json:"api_key,omitempty"`
}
type channelInfo struct {
	channel
	HasAPIKey bool  `json:"has_api_key"`
	Revision  int64 `json:"revision"`
}

func (c *channelInput) validate() bool {
	if c.Kind == "" {
		c.Kind = "openai"
	}
	switch c.Kind {
	case "openai", "anthropic", "ollama", "llama_server":
	default:
		return false
	}
	if (c.Quota != nil && *c.Quota < 0) || !valid(c.Name) || !validModels(c.Models) {
		return false
	}
	if c.BaseURL == "" {
		return c.APIKey == ""
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(c.BaseURL, "?#") || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	for _, ch := range c.APIKey {
		if ch < 33 || ch > 126 {
			return false
		}
	}
	if c.APIKey != "" && (strings.Contains(c.Name, c.APIKey) || strings.Contains(c.BaseURL, c.APIKey) || strings.Contains(strings.Join(c.Models, ", "), c.APIKey)) {
		return false
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	return true
}

type upstream struct{ kind, base, key, name string }

// A single snapshot distinguishes an invalid credential (no rows) from
// a valid lease without matches (one NULL row). Only load a key for chat.
func allowed(db interface {
	Query(string, ...any) (*sql.Rows, error)
}, key string, now time.Time, target string) ([]model, upstream, int64, error) {
	var dest upstream
	var expiresAt int64
	rows, err := db.Query(`WITH candidates AS (
 SELECT c.name,c.type,c.base_url,m.value AS model,
 CASE WHEN ?<>'' THEN c.api_key END AS secret
 FROM channels c,json_each(c.models) m
 WHERE c.disabled=0 AND (?='' OR (m.value=? AND c.base_url<>''))
 )
 SELECT DISTINCT c.model,c.type,c.base_url,c.secret,c.name,l.expires_at FROM leases l
 LEFT JOIN candidates c ON c.model IN (SELECT value FROM json_each(l.models))
 WHERE l.key_hash=? AND l.status='active' AND l.issued_at<=? AND l.expires_at>?
 ORDER BY c.model,c.name`, target, target, target, digest(key), now.UnixMilli(), now.UnixMilli())
	if err != nil {
		return nil, dest, 0, err
	}
	defer rows.Close()
	list := []model{}
	found := false
	for rows.Next() {
		found = true
		var id, kind, base, secret, name sql.NullString
		if err := rows.Scan(&id, &kind, &base, &secret, &name, &expiresAt); err != nil {
			return nil, dest, 0, err
		}
		if !id.Valid {
			continue
		}
		if target != "" {
			dest = upstream{kind.String, base.String, secret.String, name.String}
			break
		}
		if len(list) == 0 || list[len(list)-1].ID != id.String {
			list = append(list, model{id.String, "model"})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, dest, 0, err
	}
	if !found {
		return nil, dest, 0, sql.ErrNoRows
	}
	return list, dest, expiresAt, nil
}
