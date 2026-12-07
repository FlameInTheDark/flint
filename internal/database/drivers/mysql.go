package drivers

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/FlameInTheDark/flint/internal/database"

	"github.com/go-sql-driver/mysql"
)

func init() {
	database.RegisterEngine(database.EngineDef{
		ID:           "mysql",
		Name:         "MySQL / MariaDB",
		Category:     database.CategorySQL,
		DefaultPort:  3306,
		Description:  "MySQL, MariaDB and compatibles (TiDB, SingleStore)",
		Capabilities: database.Capabilities{Schemas: true, Views: true, Routines: true, Indexes: true, Transactions: true, DDL: true, TableEdit: true, Explain: true},
		Form: mysqlForm,
		Connect:      connectMySQL,
	})
}

func connectMySQL(ctx context.Context, p database.Profile, secret database.SecretFunc) (database.Session, error) {
	password, err := secret(p.PasswordRef)
	if err != nil {
		return nil, err
	}
	dsn := p.DSN
	if dsn == "" {
		cfg := mysql.NewConfig()
		cfg.User = p.User
		cfg.Passwd = password
		cfg.Net = "tcp"
		cfg.Addr = fmt.Sprintf("%s:%d", p.Host, portOr(p.Port, 3306))
		cfg.DBName = p.Database
		cfg.ParseTime = true
		cfg.AllowNativePasswords = true
		cfg.Timeout = mysqlTimeout
		if tv, ok := p.Params["tls"]; ok && tv != "" {
			cfg.TLSConfig = tv
		}
		if tv, ok := p.Params["timeout"]; ok && tv != "" {
			if n, perr := strconv.Atoi(tv); perr == nil && n > 0 {
				cfg.Timeout = time.Duration(n) * time.Second
			}
		}
		for k, v := range p.Params {
			if k == "tls" || k == "timeout" {
				continue
			}
			cfg.Params[k] = v
		}
		dsn = cfg.FormatDSN()
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	configurePool(db)
	def := database.EngineByID("mysql")
	return &database.SQLSession{Def: def, Profile: p, DB: db, Dialect: myDialect{}}, nil
}

const mysqlTimeout = 10_000_000_000 // 10s in ns as time.Duration literal

func portOr(p, def int) int {
	if p != 0 {
		return p
	}
	return def
}

type myDialect struct{}

func (myDialect) QuoteIdent(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

func (myDialect) QualifiedName(schema, table string) string {
	if schema == "" {
		return myDialect{}.QuoteIdent(table)
	}
	return myDialect{}.QuoteIdent(schema) + "." + myDialect{}.QuoteIdent(table)
}

func (myDialect) Paginate(query string, limit, offset int) string {
	q := strings.TrimSuffix(strings.TrimSpace(query), ";")
	return fmt.Sprintf("%s LIMIT %d OFFSET %d", q, limit, offset)
}

func (myDialect) Schemas(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT schema_name FROM information_schema.schemata
		WHERE schema_name NOT IN ('information_schema','performance_schema','sys')
		ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	return scanStrings(rows)
}

func (myDialect) Schema(ctx context.Context, db *sql.DB, schema string) (*database.SchemaInfo, error) {
	info := &database.SchemaInfo{Name: schema}
	rows, err := db.QueryContext(ctx, `
		SELECT table_name, table_type, COALESCE(table_comment,'') FROM information_schema.tables
		WHERE table_schema = ? ORDER BY 1`, schema)
	if err != nil {
		return nil, err
	}
	type tn struct{ name, kind, comment string }
	var tables []tn
	for rows.Next() {
		var t tn
		if err := rows.Scan(&t.name, &t.kind, &t.comment); err != nil {
			rows.Close()
			return nil, err
		}
		if t.kind == "VIEW" {
			t.kind = "view"
		} else {
			t.kind = "table"
		}
		tables = append(tables, t)
	}
	rows.Close()
	for _, t := range tables {
		ti, err := myTableInfo(ctx, db, schema, t.name, t.kind, t.comment)
		if err != nil {
			return nil, err
		}
		info.Tables = append(info.Tables, ti)
	}
	rrows, err := db.QueryContext(ctx, `
		SELECT routine_name, routine_type, COALESCE(data_type,'') FROM information_schema.routines
		WHERE routine_schema = ? ORDER BY 1`, schema)
	if err == nil {
		defer rrows.Close()
		for rrows.Next() {
			var r database.RoutineInfo
			r.Schema = schema
			if err := rrows.Scan(&r.Name, &r.Kind, &r.Return); err == nil {
				r.Kind = strings.ToLower(r.Kind)
				info.Routines = append(info.Routines, r)
			}
		}
	}
	return info, nil
}

func myTableInfo(ctx context.Context, db *sql.DB, schema, table, kind, comment string) (database.TableInfo, error) {
	ti := database.TableInfo{Schema: schema, Name: table, Kind: kind, Comment: comment}
	rows, err := db.QueryContext(ctx, `
		SELECT column_name, column_type, is_nullable, COALESCE(column_default,''), column_key
		FROM information_schema.columns
		WHERE table_schema = ? AND table_name = ? ORDER BY ordinal_position`, schema, table)
	if err != nil {
		return ti, err
	}
	for rows.Next() {
		var c database.ColumnInfo
		var nullable, colKey string
		var def sql.NullString
		if err := rows.Scan(&c.Name, &c.Type, &nullable, &def, &colKey); err != nil {
			rows.Close()
			return ti, err
		}
		c.Nullable = nullable == "YES"
		c.Default = nullString(def)
		c.PK = colKey == "PRI"
		ti.Columns = append(ti.Columns, c)
	}
	rows.Close()

	fks, err := db.QueryContext(ctx, `
		SELECT kcu.column_name, CONCAT(kcu.referenced_table_name, '(', kcu.referenced_column_name, ')')
		FROM information_schema.key_column_usage kcu
		WHERE kcu.table_schema = ? AND kcu.table_name = ? AND kcu.referenced_table_name IS NOT NULL`, schema, table)
	if err == nil {
		ref := map[string]string{}
		for fks.Next() {
			var col, target string
			if err := fks.Scan(&col, &target); err == nil {
				ref[col] = target
			}
		}
		fks.Close()
		for i := range ti.Columns {
			if target, ok := ref[ti.Columns[i].Name]; ok {
				ti.Columns[i].FKRef = target
			}
		}
	}

	idxRows, err := db.QueryContext(ctx, `
		SELECT index_name, column_name, non_unique FROM information_schema.statistics
		WHERE table_schema = ? AND table_name = ? ORDER BY index_name, seq_in_index`, schema, table)
	if err == nil {
		byName := map[string]*database.IndexInfo{}
		var order []string
		for idxRows.Next() {
			var name, col string
			var nonUnique int
			if err := idxRows.Scan(&name, &col, &nonUnique); err != nil {
				continue
			}
			idx := byName[name]
			if idx == nil {
				idx = &database.IndexInfo{Name: name, Unique: nonUnique == 0, Primary: name == "PRIMARY"}
				byName[name] = idx
				order = append(order, name)
			}
			idx.Columns = append(idx.Columns, col)
		}
		idxRows.Close()
		for _, name := range order {
			ti.Indexes = append(ti.Indexes, *byName[name])
		}
	}
	return ti, nil
}

func (myDialect) TableDDL(ctx context.Context, db *sql.DB, schema, table string) (string, error) {
	// Native SHOW CREATE is exact (checks, collations, auto_increment).
	var name, create string
	q := "SHOW CREATE TABLE " + myDialect{}.QualifiedName(schema, table)
	err := db.QueryRowContext(ctx, q).Scan(&name, &create)
	if err == nil && create != "" {
		return create, nil
	}
	ti, err := myTableInfo(ctx, db, schema, table, "table", "")
	if err != nil {
		return "", err
	}
	return database.GenerateCreateTable(myDialect{}, ti), nil
}

var mysqlForm = []database.FieldSpec{
	{Key: "host", Label: "Host", Kind: database.FieldText, Target: "host", Placeholder: "localhost", Required: true},
	{Key: "port", Label: "Port", Kind: database.FieldNumber, Target: "port", Default: "3306"},
	{Key: "database", Label: "Database", Kind: database.FieldText, Target: "database", Placeholder: "app", Help: "Optional — empty connects without a default schema"},
	{Key: "user", Label: "User", Kind: database.FieldText, Target: "user", Placeholder: "root", Required: true},
	{Key: "password", Label: "Password", Kind: database.FieldPassword, Target: "password", Placeholder: "Password (stored in vault)"},
	{Key: "tls", Label: "TLS", Kind: database.FieldSelect, Target: "param:tls", Section: "advanced", Options: []database.FieldOption{
		{Value: "", Label: "(driver default)"},
		{Value: "preferred", Label: "preferred"},
		{Value: "true", Label: "true (verify)"},
		{Value: "skip-verify", Label: "skip-verify"},
		{Value: "false", Label: "false"},
	}},
	{Key: "timeout", Label: "Connect timeout (s)", Kind: database.FieldNumber, Target: "param:timeout", Section: "advanced", Placeholder: "10"},
	{Key: "dsn", Label: "Connection string (DSN)", Kind: database.FieldText, Target: "dsn", Section: "advanced", Placeholder: "user:pass@tcp(host:3306)/db?tls=preferred", Help: "Overrides fields above (kept out of project files)"},
}

