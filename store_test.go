package main

import (
	"database/sql"
	"fmt"
	"testing"
)

func TestMigrationVersion(t *testing.T) {
	for _, version := range []int{-1, 6} {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err = db.Exec(fmt.Sprintf("PRAGMA user_version=%d; CREATE TABLE leases(other TEXT)", version)); err != nil {
			t.Fatal(err)
		}
		if err = migrate(db); err == nil || err.Error() != "unknown database version" {
			t.Errorf("v%d: %v", version, err)
		}
	}
	path := t.TempDir() + "/db"
	for range 2 {
		db, err := openStore(path)
		if err != nil {
			t.Fatal(err)
		}
		var version int
		err = db.QueryRow("PRAGMA user_version").Scan(&version)
		db.Close()
		if err != nil || version != 5 {
			t.Fatalf("version %d: %v", version, err)
		}
	}
}

func TestMigrationRollback(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Force the second step to fail after the first has altered channels.
	if _, err = db.Exec(schema + "ALTER TABLE leases ADD COLUMN purpose TEXT;"); err != nil {
		t.Fatal(err)
	}
	if err = migrate(db); err == nil {
		t.Fatal("expected migration failure")
	}
	var version, columns int
	if err = db.QueryRow("SELECT user_version,(SELECT count(*) FROM pragma_table_info('channels')) FROM pragma_user_version").Scan(&version, &columns); err != nil || version != 0 || columns != 3 {
		t.Fatalf("after rollback v%d, %d columns: %v", version, columns, err)
	}
}
