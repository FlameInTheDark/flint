package drivers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/FlameInTheDark/flint/internal/database"
)

// DuckDB ships without a pure-Go driver (the popular Go driver is cgo,
// which would break Flint's CGO_ENABLED=0 release builds). The engine
// therefore shells out to the `duckdb` CLI — the same optional-external-
// tool pattern Flint already uses for git and delve — when it is on PATH.
func init() {
	database.RegisterEngine(database.EngineDef{
		ID:           "duckdb",
		Name:         "DuckDB",
		Category:     database.CategorySQL,
		Description:  "DuckDB via the `duckdb` CLI (install duckdb to enable)",
		Capabilities: database.Capabilities{Schemas: true, Views: true, Routines: false, Indexes: false, Transactions: true, DDL: true, TableEdit: true, Explain: true},
		Form: duckdbForm,
		Connect:      connectDuckDB,
	})
}

type duckSession struct {
	def     *database.EngineDef
	profile database.Profile
	bin     string
	file    string
}

var _ database.Session = (*duckSession)(nil)

func connectDuckDB(ctx context.Context, p database.Profile, secret database.SecretFunc) (database.Session, error) {
	bin, err := exec.LookPath("duckdb")
	if err != nil {
		return nil, fmt.Errorf("duckdb CLI not found on PATH (install DuckDB to use this engine)")
	}
	file := p.Database
	if file == "" {
		file = p.Host
	}
	return &duckSession{def: database.EngineByID("duckdb"), profile: p, bin: bin, file: file}, nil
}

func (s *duckSession) Engine() *database.EngineDef { return s.def }
func (s *duckSession) Close() error                { return nil }

func (s *duckSession) run(ctx context.Context, args ...string) ([]byte, error) {
	full := []string{}
	if s.file != "" && s.file != ":memory:" {
		full = append(full, s.file)
	}
	if s.profile.ReadOnly && s.file != "" && s.file != ":memory:" {
		full = append(full, "-readonly")
	}
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, s.bin, full...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("duckdb: %s", firstLine(msg))
	}
	return stdout.Bytes(), nil
}

func (s *duckSession) Ping(ctx context.Context) error {
	_, err := s.run(ctx, "-batch", "-c", "SELECT 1")
	return err
}

func (s *duckSession) Query(ctx context.Context, text string, maxRows int) (*database.Result, error) {
	if maxRows <= 0 {
		maxRows = 1000
	}
	kind := database.Classify(text)
	if s.profile.ReadOnly && !database.IsReadOnlyStatement(kind) {
		return nil, fmt.Errorf("profile %q is read-only: %s statements are rejected", s.profile.DisplayName(), kind)
	}
	start := time.Now()
	out, err := s.run(ctx, "-json", "-batch", "-c", text)
	if err != nil {
		return nil, err
	}
	res, err := parseDuckJSON(out, maxRows)
	if err != nil {
		return nil, err
	}
	res.Elapsed = time.Since(start)
	res.Statement = string(kind)
	res.IsQuery = true
	return res, nil
}

func (s *duckSession) Exec(ctx context.Context, text string) (*database.Result, error) {
	kind := database.Classify(text)
	if s.profile.ReadOnly && !database.IsReadOnlyStatement(kind) && kind != database.StmtSelect {
		return nil, fmt.Errorf("profile %q is read-only: %s statements are rejected", s.profile.DisplayName(), kind)
	}
	start := time.Now()
	if database.Classify(text) == database.StmtSelect {
		return s.Query(ctx, text, 1000)
	}
	out, err := s.run(ctx, "-batch", "-c", text)
	if err != nil {
		return nil, err
	}
	_ = out
	return &database.Result{Affected: -1, Elapsed: time.Since(start), Statement: string(kind)}, nil
}

func (s *duckSession) Schemas(ctx context.Context) ([]string, error) {
	res, err := s.Query(ctx, `SELECT schema_name FROM information_schema.schemata ORDER BY 1`, 1000)
	if err != nil {
		return []string{"main"}, nil
	}
	var out []string
	for _, r := range res.Rows {
		if len(r) > 0 {
			out = append(out, database.FormatValue(r[0]))
		}
	}
	if len(out) == 0 {
		return []string{"main"}, nil
	}
	return out, nil
}

func (s *duckSession) Schema(ctx context.Context, schema string) (*database.SchemaInfo, error) {
	info := &database.SchemaInfo{Name: schema}
	res, err := s.Query(ctx, fmt.Sprintf(`SELECT table_name, table_type FROM information_schema.tables WHERE table_schema='%s' ORDER BY 1`, strings.ReplaceAll(schema, "'", "''")), 10000)
	if err != nil {
		return nil, err
	}
	for _, r := range res.Rows {
		if len(r) < 2 {
			continue
		}
		kind := "table"
		if strings.EqualFold(database.FormatValue(r[1]), "VIEW") {
			kind = "view"
		}
		ti := database.TableInfo{Schema: schema, Name: database.FormatValue(r[0]), Kind: kind}
		cols, err := s.Query(ctx, fmt.Sprintf(`SELECT column_name, data_type, is_nullable FROM information_schema.columns WHERE table_schema='%s' AND table_name='%s' ORDER BY ordinal_position`,
			strings.ReplaceAll(schema, "'", "''"), strings.ReplaceAll(ti.Name, "'", "''")), 10000)
		if err == nil {
			for _, cr := range cols.Rows {
				if len(cr) < 3 {
					continue
				}
				ti.Columns = append(ti.Columns, database.ColumnInfo{
					Name:     database.FormatValue(cr[0]),
					Type:     database.FormatValue(cr[1]),
					Nullable: database.FormatValue(cr[2]) == "YES",
				})
			}
		}
		info.Tables = append(info.Tables, ti)
	}
	return info, nil
}

func (s *duckSession) TableDDL(ctx context.Context, schema, table string) (string, error) {
	q := fmt.Sprintf(`SELECT sql FROM duckdb_tables() WHERE schema_name='%s' AND table_name='%s' UNION ALL SELECT sql FROM duckdb_views() WHERE schema_name='%s' AND view_name='%s'`,
		strings.ReplaceAll(schema, "'", "''"), strings.ReplaceAll(table, "'", "''"),
		strings.ReplaceAll(schema, "'", "''"), strings.ReplaceAll(table, "'", "''"))
	res, err := s.Query(ctx, q, 10)
	if err != nil {
		return "", err
	}
	for _, r := range res.Rows {
		if len(r) > 0 {
			if ddl := database.FormatValue(r[0]); ddl != "" && ddl != "NULL" {
				return ddl, nil
			}
		}
	}
	info, err := s.Schema(ctx, schema)
	if err != nil {
		return "", err
	}
	for _, t := range info.Tables {
		if t.Name == table {
			return database.GenerateCreateTable(duckDialect{}, t), nil
		}
	}
	return "", fmt.Errorf("table %q not found", table)
}

type duckDialect struct{}

func (duckDialect) QuoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
func (duckDialect) QualifiedName(schema, table string) string {
	if schema == "" || schema == "main" {
		return duckDialect{}.QuoteIdent(table)
	}
	return duckDialect{}.QuoteIdent(schema) + "." + duckDialect{}.QuoteIdent(table)
}
func (duckDialect) Paginate(query string, limit, offset int) string {
	return fmt.Sprintf("%s LIMIT %d OFFSET %d", strings.TrimSuffix(strings.TrimSpace(query), ";"), limit, offset)
}

// The remaining Dialect methods exist only so GenerateCreateTable can
// consume duckDialect; the CLI session above serves introspection itself.
func (duckDialect) Schemas(ctx context.Context, db *sql.DB) ([]string, error) {
	return []string{"main"}, nil
}
func (duckDialect) Schema(ctx context.Context, db *sql.DB, schema string) (*database.SchemaInfo, error) {
	return &database.SchemaInfo{Name: schema}, nil
}
func (duckDialect) TableDDL(ctx context.Context, db *sql.DB, schema, table string) (string, error) {
	return "", fmt.Errorf("duckdb CLI session handles DDL itself")
}

// parseDuckJSON parses `duckdb -json` output preserving column order
// (objects decode key-by-key via the token stream).
func parseDuckJSON(data []byte, maxRows int) (*database.Result, error) {
	trimmed := bytes.TrimSpace(data)
	res := &database.Result{Affected: -1}
	if len(trimmed) == 0 || string(trimmed) == "[]" {
		return res, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("duckdb: invalid JSON output: %w", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return nil, fmt.Errorf("duckdb: unexpected JSON output")
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if d, ok := tok.(json.Delim); !ok || d != '{' {
			return nil, fmt.Errorf("duckdb: unexpected JSON row")
		}
		var row []database.Value
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, _ := kt.(string)
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return nil, err
			}
			idx := len(row)
			for idx < len(res.Columns) && res.Columns[idx].Name != key {
				if len(res.Rows) == 0 {
					break
				}
				idx++
			}
			if len(res.Rows) == 0 {
				// First row defines columns in output order.
				res.Columns = append(res.Columns, database.Column{Name: key})
				idx = len(res.Columns) - 1
			}
			// Subsequent rows: find column by name.
			if len(res.Rows) > 0 {
				idx = -1
				for i, c := range res.Columns {
					if c.Name == key {
						idx = i
						break
					}
				}
				if idx < 0 {
					continue
				}
			}
			for len(row) <= idx {
				row = append(row, nil)
			}
			row[idx] = duckValue(raw)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		if len(res.Rows) == 0 {
			for len(row) < len(res.Columns) {
				row = append(row, nil)
			}
		}
		if len(res.Rows) >= maxRows {
			res.Truncated = true
			break
		}
		res.Rows = append(res.Rows, row)
	}
	return res, nil
}

func duckValue(raw json.RawMessage) database.Value {
	s := strings.TrimSpace(string(raw))
	if s == "null" {
		return nil
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return str
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		if f == float64(int64(f)) {
			return int64(f)
		}
		return f
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b
	}
	return s
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

var duckdbForm = []database.FieldSpec{
	{Key: "path", Label: "File path", Kind: database.FieldPath, Target: "database", Placeholder: "app.duckdb — empty or :memory:", Help: "Runs through the duckdb CLI (must be on PATH). Empty = in-memory."},
}

