package drivers_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/FlameInTheDark/flint/internal/database"
	_ "github.com/FlameInTheDark/flint/internal/database/all"
)

// TestSQLiteEndToEnd drives the full stack (profile → registry →
// connector → session → introspection/DDL) against a real temp-file
// SQLite database. SQLite is the one engine that needs no server, so
// this runs in CI unconditionally.
func TestSQLiteEndToEnd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	p := database.Profile{ID: "lite", Name: "Test", Engine: "sqlite", Database: path}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	sess, err := database.ConnectProfile(ctx, p, func(ref string) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if err := sess.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Exec(ctx, `CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL, score REAL, data BLOB)`); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Exec(ctx, `INSERT INTO users (id, name, score) VALUES (1, 'ada', 9.5), (2, 'grace', NULL)`); err != nil {
		t.Fatal(err)
	}
	res, err := sess.Query(ctx, `SELECT id, name, score FROM users ORDER BY id`, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 2 || len(res.Columns) != 3 {
		t.Fatalf("query result = %+v", res)
	}
	if database.FormatValue(res.Rows[0][1]) != "ada" || !database.IsNull(res.Rows[1][2]) {
		t.Fatalf("row values wrong: %+v", res.Rows)
	}

	schemas, err := sess.Schemas(ctx)
	if err != nil || len(schemas) != 1 || schemas[0] != "main" {
		t.Fatalf("schemas = %v, %v", schemas, err)
	}
	info, err := sess.Schema(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Tables) != 1 || info.Tables[0].Name != "users" {
		t.Fatalf("schema tables = %+v", info.Tables)
	}
	cols := info.Tables[0].Columns
	if len(cols) != 4 || !cols[0].PK || cols[1].Nullable {
		t.Fatalf("columns = %+v", cols)
	}
	ddl, err := sess.TableDDL(ctx, "main", "users")
	if err != nil || ddl == "" {
		t.Fatalf("ddl = %q, %v", ddl, err)
	}

	// Read-only enforcement.
	p.ReadOnly = true
	var ro database.Session = sess
	_ = ro
	// (the live session was opened without ReadOnly; enforcement is
	// covered by a dedicated session below)
	roSess, err := database.ConnectProfile(ctx, p, func(ref string) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	defer roSess.Close()
	if _, err := roSess.Exec(ctx, `DELETE FROM users WHERE id = 1`); err == nil {
		t.Fatal("read-only session must reject DELETE")
	}
	if _, err := roSess.Query(ctx, `SELECT count(*) FROM users`, 10); err != nil {
		t.Fatalf("read-only session must allow SELECT: %v", err)
	}
}

// TestSQLiteReadOnlyProfile verifies the ReadOnly flag maps to
// mode=ro in the DSN: reads succeed, writes are rejected by SQLite.
func TestSQLiteReadOnlyProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ro.db")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	secret := func(ref string) (string, error) { return "", nil }
	w := database.Profile{ID: "w", Engine: "sqlite", Database: path}
	sess, err := database.ConnectProfile(ctx, w, secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Exec(ctx, `CREATE TABLE t (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}
	ro := database.Profile{ID: "r", Engine: "sqlite", Database: path, ReadOnly: true}
	sess, err = database.ConnectProfile(ctx, ro, secret)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if _, err := sess.Query(ctx, `SELECT count(*) FROM t`, 10); err != nil {
		t.Fatalf("read on ro db: %v", err)
	}
	if _, err := sess.Exec(ctx, `INSERT INTO t VALUES (1)`); err == nil {
		t.Fatal("write on read-only SQLite must fail")
	}
}

func TestEnginesRegistered(t *testing.T) {
	want := []string{"postgres", "mysql", "sqlite", "sqlserver", "clickhouse", "duckdb", "mongodb", "redis", "cassandra", "elasticsearch"}
	for _, id := range want {
		if database.EngineByID(id) == nil {
			t.Errorf("engine %q not registered", id)
		}
	}
}
