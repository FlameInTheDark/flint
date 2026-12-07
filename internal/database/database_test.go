package database_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/FlameInTheDark/flint/internal/database"
	"github.com/FlameInTheDark/flint/internal/secrets"
)

func TestSplitStatements(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want int
	}{
		{"simple", "SELECT 1; SELECT 2;", 2},
		{"no trailing", "SELECT 1", 1},
		{"string semi", "SELECT ';'; SELECT 2", 2},
		{"escaped quote", "SELECT 'it''s; ok'; SELECT 2", 2},
		{"line comment", "SELECT 1; -- comment;\nSELECT 2;", 2},
		{"block comment", "SELECT /* ; */ 1; SELECT 2", 2},
		{"comment only", "-- just a comment;\n", 0},
		{"hash comment", "# hi\nSELECT 1; # tail\nSELECT 2;", 2},
		{"hash only", "# just a comment\n", 0},
		{"pg dollar", "CREATE FUNCTION f() RETURNS void AS $$ BEGIN RAISE NOTICE ';'; END; $$ LANGUAGE plpgsql; SELECT 1;", 2},
		{"pg dollar tag", "CREATE FUNCTION f() RETURNS void AS $body$ BEGIN PERFORM 1; END; $body$ LANGUAGE plpgsql; SELECT 1", 2},
		{"mysql delimiter", "DELIMITER //\nCREATE PROCEDURE p() BEGIN SELECT 1; SELECT 2; END//\nDELIMITER ;\nSELECT 3;", 2},
		{"ident quoted", "SELECT * FROM \"weird;name\"; SELECT 1", 2},
	}
	for _, tc := range cases {
		got := database.SplitStatements(tc.in)
		if len(got) != tc.want {
			t.Errorf("%s: got %d statements %q, want %d", tc.name, len(got), got, tc.want)
		}
	}
	// Line comments must not leak into statements sent to the server
	// (engines without "#" comments would reject them).
	for _, s := range database.SplitStatements("# c\nSELECT 1; -- x\nSELECT 2;") {
		if contains(s, "#") || contains(s, "-- x") {
			t.Errorf("comment text leaked into statement %q", s)
		}
	}
	// The DELIMITER case must keep the procedure body whole.
	joined := database.SplitStatements("DELIMITER //\nCREATE PROCEDURE p() BEGIN SELECT 1; SELECT 2; END//\nDELIMITER ;\nSELECT 3;")
	if len(joined) == 2 && !contains(joined[0], "SELECT 1; SELECT 2;") {
		t.Errorf("delimiter procedure body split wrongly: %q", joined[0])
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}

func TestClassify(t *testing.T) {
	cases := map[string]database.StatementKind{
		"SELECT 1":                         database.StmtSelect,
		"-- c\n update t set a=1":          database.StmtUpdate,
		"# c\nSELECT 1":                    database.StmtSelect,
		"# c\nUPDATE t SET a=1":            database.StmtUpdate,
		"/* c */ INSERT INTO t VALUES (1)": database.StmtInsert,
		"WITH x AS (SELECT 1) INSERT INTO t SELECT * FROM x": database.StmtInsert,
		"WITH x AS (SELECT 1) SELECT * FROM x":               database.StmtSelect,
		"WITH x AS (SELECT 1) DELETE FROM t USING x":         database.StmtDelete,
		"CREATE TABLE t (a int)":                             database.StmtDDL,
		"DROP TABLE t":                                       database.StmtDDL,
		"EXPLAIN SELECT 1":                                   database.StmtSelect,
		"PRAGMA table_info(t)":                               database.StmtSelect,
		"GRANT SELECT ON t TO r":                             database.StmtDDL,
		"BEGIN":                                              database.StmtOther,
		"'SELECT 1'":                                         database.StmtOther,
		"64":                                                 database.StmtOther,
	}
	for in, want := range cases {
		if got := database.Classify(in); got != want {
			t.Errorf("Classify(%q) = %s, want %s", in, got, want)
		}
	}
	if !database.IsReadOnlyStatement(database.StmtSelect) || database.IsReadOnlyStatement(database.StmtUpdate) {
		t.Fatal("read-only classification wrong")
	}
}

func TestFormatValue(t *testing.T) {
	if database.FormatValue(nil) != "NULL" {
		t.Fatal("nil must render NULL")
	}
	if database.FormatValue([]byte{0, 1}) != "<blob 2 bytes>" {
		t.Fatal("binary blob must render size form")
	}
	if database.FormatValue(int64(42)) != "42" {
		t.Fatal("int64 render")
	}
	if database.FormatValue("txt") != "txt" {
		t.Fatal("string render")
	}
}

func TestStoreRoundTripAndProjectSecretsStripped(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	profiles := []database.Profile{
		{ID: "pg1", Name: "Local PG", Engine: "postgres", Host: "localhost", Port: 5432, Database: "app", User: "dev", PasswordRef: secrets.VaultKey("pg1"), DSN: "postgres://dev:secret@h/db"},
		{ID: "pg2", Name: "Shared", Engine: "postgres", Host: "db.internal", Database: "app", PasswordRef: "env:PGPASSWORD", Project: true},
	}
	if err := database.SaveGlobalProfiles(profiles); err != nil {
		t.Fatal(err)
	}
	if err := database.SaveProjectProfiles(root, profiles); err != nil {
		t.Fatal(err)
	}
	// Project file must not carry the DSN (secret material).
	raw, err := os.ReadFile(filepath.Join(root, ".flint", "connections.json"))
	if err != nil {
		t.Fatal(err)
	}
	if contains(string(raw), "secret@h") || contains(string(raw), "postgres://dev") {
		t.Fatalf("project file leaked DSN: %s", raw)
	}
	loaded, err := database.LoadProfiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 2 {
		t.Fatalf("loaded %d profiles, want 2", len(loaded))
	}
	byID := map[string]database.Profile{}
	for _, p := range loaded {
		byID[p.ID] = p
	}
	if !byID["pg2"].Project {
		t.Fatal("pg2 must be marked project")
	}
	if byID["pg1"].PasswordRef == "" {
		t.Fatal("global profile lost its password ref")
	}
	// Redacted export drops refs and DSNs.
	red := byID["pg1"].Redacted()
	if red.PasswordRef != "" || red.DSN != "" {
		t.Fatal("Redacted() leaked secret fields")
	}
}

func TestSecretsVault(t *testing.T) {
	dir := t.TempDir()
	v := secrets.NewVaultAt(filepath.Join(dir, "secrets.json"))
	if err := v.Set("database/x/password", "hunter2"); err != nil {
		t.Fatal(err)
	}
	got, err := secrets.Resolve(v, "database/x/password")
	if err != nil || got != "hunter2" {
		t.Fatalf("resolve = %q, %v", got, err)
	}
	// Reload from disk (fresh instance) must see the value.
	v2 := secrets.NewVaultAt(filepath.Join(dir, "secrets.json"))
	if s, err := v2.Get("database/x/password"); err != nil || s != "hunter2" {
		t.Fatalf("persisted vault = %q, %v", s, err)
	}
	t.Setenv("MY_SECRET", "envval")
	if s, err := secrets.Resolve(v, "env:MY_SECRET"); err != nil || s != "envval" {
		t.Fatalf("env resolve = %q, %v", s, err)
	}
	if _, err := secrets.Resolve(v, "env:DEFINITELY_UNSET_VAR_X"); err == nil {
		t.Fatal("unset env var must error")
	}
}
