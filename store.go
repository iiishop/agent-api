package main

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"modernc.org/sqlite"
)

const schema = `
BEGIN;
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
INSERT OR IGNORE INTO settings(id) VALUES(1);
COMMIT;`

func openStore(path string) (*sql.DB, error) {
	if path == "" {
		return nil, errors.New("missing database path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

type channel struct {
	Name     string   `json:"name"`
	Models   []string `json:"models"`
	Disabled bool     `json:"disabled"`
}
type lease struct {
	Issue  string   `json:"issue"`
	Models []string `json:"models"`
	Limit  int64    `json:"limit"`
	TTL    string   `json:"ttl"`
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

func duplicate(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && e.Code() == 1555 // SQLITE_CONSTRAINT_PRIMARYKEY
}

type model struct {
	ID     string `json:"id"`
	Object string `json:"object"`
}

// Keep a valid empty scope distinct from an invalid credential.
func allowed(db *sql.DB, key string, now time.Time) ([]model, error) {
	var ids string
	err := db.QueryRow(`SELECT models FROM leases WHERE key_hash=? AND status='active' AND expires_at>?`, digest(key), now.UnixMilli()).Scan(&ids)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT DISTINCT m.value FROM channels c,json_each(c.models) m
 WHERE c.disabled=0 AND m.value IN (SELECT value FROM json_each(?)) ORDER BY m.value`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []model{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result = append(result, model{id, "model"})
	}
	return result, rows.Err()
}
