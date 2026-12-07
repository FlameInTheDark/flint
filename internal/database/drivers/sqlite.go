package drivers

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strings"

	"github.com/FlameInTheDark/flint/internal/database"

	_ "modernc.org/sqlite"
)

func init() {
	database.RegisterEngine(database.EngineDef{
		ID:           "sqlite",
		Name:         "SQLite",
		Category:     database.CategorySQL,
		Description:  "Local SQLite database files (and :memory:)",
		Capabilities: database.Capabilities{Schemas: true, Views: true, Routines: false, Indexes: true, Transactions: true, DDL: true, TableEdit: true, Explain: true},
		Form: sqliteForm,
		Connect:      connectSQLite,
	})
}

func connectSQLite(ctx context.Context, p database.Profile, secret database.SecretFunc) (database.Session, error) {
	dsn := p.DSN
	if dsn == "" {
		path := p.Database
		if path == "" {
			path = p.Host // host doubles as the file path in the dialog
		}
		if path == "" {
			return nil, fmt.Errorf("sqlite: database file path is required")
		}
		dsn = path
		q := url.Values{}
		for k, v := range p.Params {
			q.Add(k, v)
		}
		if p.ReadOnly {
			if _, ok := p.Params["mode"]; !ok {
				q.Set("mode", "ro")
			}
		}
		if len(q) > 0 {
			sep := "?"
			if strings.Contains(dsn, "?") {
				sep = "&"
			}
			dsn += sep + q.Encode()
		}
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One connection: file DBs stay consistent and :memory: survives.
	db.SetMaxOpenConns(1)
	def := database.EngineByID("sqlite")
	return &database.SQLSession{Def: def, Profile: p, DB: db, Dialect: liteDialect{}}, nil
}

type liteDialect struct{}

func (liteDialect) QuoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func (liteDialect) QualifiedName(schema, table string) string {
	// Schema is a database name (main/attached); qualifying is only valid
	// across attached databases, which the explorer exposes as schemas.
	if schema != "" && schema != "main" {
		return liteDialect{}.QuoteIdent(schema) + "." + liteDialect{}.QuoteIdent(table)
	}
	return liteDialect{}.QuoteIdent(table)
}

func (liteDialect) Paginate(query string, limit, offset int) string {
	q := strings.TrimSuffix(strings.TrimSpace(query), ";")
	return fmt.Sprintf("%s LIMIT %d OFFSET %d", q, limit, offset)
}

func (liteDialect) Schemas(ctx context.Context, db *sql.DB) ([]string, error) {
	// v1 introspects the main database only; attached databases surface
	// as schemas in a later milestone (pragma arguments cannot be
	// schema-qualified through the table-valued form we use).
	return []string{"main"}, nil
}

func (liteDialect) Schema(ctx context.Context, db *sql.DB, schema string) (*database.SchemaInfo, error) {
	info := &database.SchemaInfo{Name: schema}
	rows, err := db.QueryContext(ctx, `
		SELECT name, type FROM sqlite_master
		WHERE type IN ('table','view') AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	type tn struct{ name, kind string }
	var tables []tn
	for rows.Next() {
		var t tn
		if err := rows.Scan(&t.name, &t.kind); err != nil {
			rows.Close()
			return nil, err
		}
		tables = append(tables, t)
	}
	rows.Close()
	for _, t := range tables {
		ti, err := liteTableInfo(ctx, db, schema, t.name, t.kind)
		if err != nil {
			return nil, err
		}
		info.Tables = append(info.Tables, ti)
	}
	return info, nil
}

func liteTableInfo(ctx context.Context, db *sql.DB, schema, table, kind string) (database.TableInfo, error) {
	ti := database.TableInfo{Schema: schema, Name: table, Kind: kind}
	// table_xinfo includes hidden/generated columns; pk is the 1-based
	// position in the primary key (0 = not PK). Pragma args take the bare
	// table name as a string literal.
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`SELECT name, type, "notnull", COALESCE(dflt_value,''), pk FROM pragma_table_xinfo(%s) ORDER BY cid`, sqlString(table)))
	if err != nil {
		return ti, err
	}
	for rows.Next() {
		var c database.ColumnInfo
		var notnull, pk int
		var def sql.NullString
		if err := rows.Scan(&c.Name, &c.Type, &notnull, &def, &pk); err != nil {
			rows.Close()
			return ti, err
		}
		c.Nullable = notnull == 0
		c.Default = nullString(def)
		c.PK = pk > 0
		ti.Columns = append(ti.Columns, c)
	}
	rows.Close()

	fks, err := db.QueryContext(ctx, fmt.Sprintf(`SELECT "from", "table", "to" FROM pragma_foreign_key_list(%s)`, sqlString(table)))
	if err == nil {
		ref := map[string]string{}
		for fks.Next() {
			var from, tbl, to string
			if err := fks.Scan(&from, &tbl, &to); err == nil {
				ref[from] = tbl + "(" + to + ")"
			}
		}
		fks.Close()
		for i := range ti.Columns {
			if target, ok := ref[ti.Columns[i].Name]; ok {
				ti.Columns[i].FKRef = target
			}
		}
	}

	idxRows, err := db.QueryContext(ctx, fmt.Sprintf(`SELECT name, "unique", origin FROM pragma_index_list(%s)`, sqlString(table)))
	if err == nil {
		for idxRows.Next() {
			var name, origin string
			var uniq int
			if err := idxRows.Scan(&name, &uniq, &origin); err != nil {
				continue
			}
			idx := database.IndexInfo{Name: name, Unique: uniq == 1, Primary: origin == "pk"}
			cols, err := db.QueryContext(ctx, fmt.Sprintf(`SELECT name FROM pragma_index_info(%s) ORDER BY seqno`, sqlString(idx.Name)))
			if err == nil {
				for cols.Next() {
					var col string
					if err := cols.Scan(&col); err == nil {
						idx.Columns = append(idx.Columns, col)
					}
				}
				cols.Close()
			}
			ti.Indexes = append(ti.Indexes, idx)
		}
		idxRows.Close()
	}
	return ti, nil
}

func (liteDialect) TableDDL(ctx context.Context, db *sql.DB, schema, table string) (string, error) {
	var sqlText sql.NullString
	err := db.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE name = ?`, table).Scan(&sqlText)
	if err == nil && sqlText.Valid && sqlText.String != "" {
		return sqlText.String, nil
	}
	ti, err := liteTableInfo(ctx, db, schema, table, "table")
	if err != nil {
		return "", err
	}
	return database.GenerateCreateTable(liteDialect{}, ti), nil
}

// sqlString renders a single-quoted SQL string literal for pragma args
// (table-valued pragmas cannot take bound parameters on modernc).
func sqlString(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

var sqliteForm = []database.FieldSpec{
	{Key: "path", Label: "File path", Kind: database.FieldPath, Target: "database", Placeholder: "C:/data/app.db — or :memory:", Required: true, Help: ":memory: for an in-memory database"},
	{Key: "cache", Label: "Cache", Kind: database.FieldSelect, Target: "param:cache", Section: "advanced", Options: []database.FieldOption{
		{Value: "", Label: "(private, driver default)"},
		{Value: "shared", Label: "shared"},
	}},
	{Key: "journal", Label: "Journal mode", Kind: database.FieldSelect, Target: "param:_pragma", Section: "advanced", Help: "Applied on open via PRAGMA", Options: []database.FieldOption{
		{Value: "", Label: "(default)"},
		{Value: "journal_mode(WAL)", Label: "WAL"},
		{Value: "journal_mode(DELETE)", Label: "DELETE"},
		{Value: "journal_mode(MEMORY)", Label: "MEMORY"},
	}},
}

