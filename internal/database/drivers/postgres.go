package drivers

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/FlameInTheDark/flint/internal/database"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func init() {
	database.RegisterEngine(database.EngineDef{
		ID:           "postgres",
		Name:         "PostgreSQL",
		Category:     database.CategorySQL,
		DefaultPort:  5432,
		Description:  "PostgreSQL and compatibles (CockroachDB, TimescaleDB, Redshift)",
		Capabilities: database.Capabilities{Schemas: true, Views: true, Routines: true, Indexes: true, Transactions: true, DDL: true, TableEdit: true, Explain: true},
		Form: postgresForm,
		Connect:      connectPostgres,
	})
}

func connectPostgres(ctx context.Context, p database.Profile, secret database.SecretFunc) (database.Session, error) {
	password, err := secret(p.PasswordRef)
	if err != nil {
		return nil, err
	}
	dsn := p.DSN
	if dsn == "" {
		dsn = postgresDSN(p, password)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	configurePool(db)
	def := database.EngineByID("postgres")
	return &database.SQLSession{Def: def, Profile: p, DB: db, Dialect: pgDialect{}}, nil
}

// postgresDSN builds a keyword/value DSN (secret stays out of any error).
func postgresDSN(p database.Profile, password string) string {
	var b strings.Builder
	kv := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s='%s' ", k, strings.ReplaceAll(v, "'", `\'`))
		}
	}
	kv("host", p.Host)
	if p.Port != 0 {
		kv("port", fmt.Sprint(p.Port))
	}
	kv("dbname", p.Database)
	kv("user", p.User)
	kv("password", password)
	ssl := p.SSLMode
	if ssl == "" {
		ssl = "prefer"
	}
	kv("sslmode", ssl)
	for k, v := range p.Params {
		kv(k, v)
	}
	return strings.TrimSpace(b.String())
}

type pgDialect struct{}

func (pgDialect) QuoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func (pgDialect) QualifiedName(schema, table string) string {
	if schema == "" {
		return pgDialect{}.QuoteIdent(table)
	}
	return pgDialect{}.QuoteIdent(schema) + "." + pgDialect{}.QuoteIdent(table)
}

func (pgDialect) Paginate(query string, limit, offset int) string {
	q := strings.TrimSuffix(strings.TrimSpace(query), ";")
	return fmt.Sprintf("SELECT * FROM (%s) AS _flint_page LIMIT %d OFFSET %d", q, limit, offset)
}

func (pgDialect) Schemas(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT schema_name FROM information_schema.schemata
		WHERE schema_name NOT IN ('pg_catalog','information_schema')
		  AND schema_name NOT LIKE 'pg_toast%'
		  AND schema_name NOT LIKE 'pg_temp_%'
		ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanStrings(rows)
}

func (pgDialect) Schema(ctx context.Context, db *sql.DB, schema string) (*database.SchemaInfo, error) {
	info := &database.SchemaInfo{Name: schema}
	rows, err := db.QueryContext(ctx, `
		SELECT table_name, table_type FROM information_schema.tables
		WHERE table_schema = $1 ORDER BY 1`, schema)
	if err != nil {
		return nil, err
	}
	type tn struct{ name, kind string }
	var tables []tn
	for rows.Next() {
		var name, typ string
		if err := rows.Scan(&name, &typ); err != nil {
			rows.Close()
			return nil, err
		}
		kind := "table"
		if typ == "VIEW" {
			kind = "view"
		}
		tables = append(tables, tn{name, kind})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Materialized views live outside information_schema.
	mrows, err := db.QueryContext(ctx, `SELECT matviewname FROM pg_matviews WHERE schemaname = $1 ORDER BY 1`, schema)
	if err == nil {
		for mrows.Next() {
			var name string
			if err := mrows.Scan(&name); err == nil {
				tables = append(tables, tn{name, "materialized view"})
			}
		}
		mrows.Close()
	}

	for _, t := range tables {
		ti, err := pgTableInfo(ctx, db, schema, t.name, t.kind)
		if err != nil {
			return nil, err
		}
		info.Tables = append(info.Tables, ti)
	}
	rrows, err := db.QueryContext(ctx, `
		SELECT routine_name, routine_type, COALESCE(data_type,'') FROM information_schema.routines
		WHERE routine_schema = $1 ORDER BY 1`, schema)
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
	srows, err := db.QueryContext(ctx, `SELECT sequencename, data_type FROM pg_sequences WHERE schemaname = $1 ORDER BY 1`, schema)
	if err == nil {
		defer srows.Close()
		for srows.Next() {
			var s database.SequenceInfo
			if err := srows.Scan(&s.Name, &s.Type); err == nil {
				info.Sequences = append(info.Sequences, s)
			}
		}
	}
	return info, nil
}

func pgTableInfo(ctx context.Context, db *sql.DB, schema, table, kind string) (database.TableInfo, error) {
	ti := database.TableInfo{Schema: schema, Name: table, Kind: kind}
	rows, err := db.QueryContext(ctx, `
		SELECT column_name, data_type, COALESCE(character_maximum_length::text,''),
		       COALESCE(numeric_precision::text,''), COALESCE(numeric_scale::text,''),
		       is_nullable, COALESCE(column_default,'')
		FROM information_schema.columns
		WHERE table_schema = $1 AND table_name = $2 ORDER BY ordinal_position`, schema, table)
	if err != nil {
		return ti, err
	}
	for rows.Next() {
		var c database.ColumnInfo
		var dataType, maxLen, prec, scale, nullable, def string
		if err := rows.Scan(&c.Name, &dataType, &maxLen, &prec, &scale, &nullable, &def); err != nil {
			rows.Close()
			return ti, err
		}
		c.Type = formatPGType(dataType, maxLen, prec, scale)
		c.Nullable = nullable == "YES"
		c.Default = def
		ti.Columns = append(ti.Columns, c)
	}
	rows.Close()

	pks, err := scanStringsErr(db.QueryContext(ctx, `
		SELECT kcu.column_name FROM information_schema.table_constraints tc
		JOIN information_schema.key_column_usage kcu
		  ON kcu.constraint_name = tc.constraint_name AND kcu.constraint_schema = tc.table_schema
		WHERE tc.constraint_type = 'PRIMARY KEY' AND tc.table_schema = $1 AND tc.table_name = $2`, schema, table))
	if err == nil {
		for i := range ti.Columns {
			for _, pk := range pks {
				if ti.Columns[i].Name == pk {
					ti.Columns[i].PK = true
				}
			}
		}
	}
	fks, err := db.QueryContext(ctx, `
		SELECT kcu.column_name, ccu.table_name || '(' || ccu.column_name || ')'
		FROM information_schema.table_constraints tc
		JOIN information_schema.key_column_usage kcu
		  ON kcu.constraint_name = tc.constraint_name AND kcu.constraint_schema = tc.table_schema
		JOIN information_schema.constraint_column_usage ccu
		  ON ccu.constraint_name = tc.constraint_name AND ccu.constraint_schema = tc.table_schema
		WHERE tc.constraint_type = 'FOREIGN KEY' AND tc.table_schema = $1 AND tc.table_name = $2`, schema, table)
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
	idxRows, err := db.QueryContext(ctx, `SELECT indexname, indexdef FROM pg_indexes WHERE schemaname = $1 AND tablename = $2`, schema, table)
	if err == nil {
		for idxRows.Next() {
			var name, def string
			if err := idxRows.Scan(&name, &def); err != nil {
				continue
			}
			idx := database.IndexInfo{Name: name, Unique: strings.Contains(def, "UNIQUE"), Primary: strings.HasSuffix(name, "_pkey"), Columns: parseParenList(def)}
			ti.Indexes = append(ti.Indexes, idx)
		}
		idxRows.Close()
	}
	return ti, nil
}

func formatPGType(dataType, maxLen, prec, scale string) string {
	switch dataType {
	case "character varying", "character", "bpchar":
		if maxLen != "" && maxLen != "-1" {
			return dataType + "(" + maxLen + ")"
		}
	case "numeric", "decimal":
		if prec != "" {
			if scale != "" {
				return dataType + "(" + prec + "," + scale + ")"
			}
			return dataType + "(" + prec + ")"
		}
	case "ARRAY":
		return "array"
	}
	return dataType
}

func (pgDialect) TableDDL(ctx context.Context, db *sql.DB, schema, table string) (string, error) {
	var def string
	// View / materialized-view definitions first.
	err := db.QueryRowContext(ctx, `SELECT view_definition FROM information_schema.views WHERE table_schema = $1 AND table_name = $2`, schema, table).Scan(&def)
	if err == nil && def != "" {
		return "CREATE VIEW " + pgDialect{}.QualifiedName(schema, table) + " AS " + strings.TrimSpace(def), nil
	}
	err = db.QueryRowContext(ctx, `SELECT definition FROM pg_matviews WHERE schemaname = $1 AND matviewname = $2`, schema, table).Scan(&def)
	if err == nil && def != "" {
		return "CREATE MATERIALIZED VIEW " + pgDialect{}.QualifiedName(schema, table) + " AS " + strings.TrimSpace(def), nil
	}
	ti, err := pgTableInfo(ctx, db, schema, table, "table")
	if err != nil {
		return "", err
	}
	return database.GenerateCreateTable(pgDialect{}, ti), nil
}

var postgresForm = []database.FieldSpec{
	{Key: "host", Label: "Host", Kind: database.FieldText, Target: "host", Placeholder: "localhost", Required: true},
	{Key: "port", Label: "Port", Kind: database.FieldNumber, Target: "port", Default: "5432"},
	{Key: "database", Label: "Database", Kind: database.FieldText, Target: "database", Placeholder: "postgres", Help: "Empty = your user name"},
	{Key: "user", Label: "User", Kind: database.FieldText, Target: "user", Placeholder: "postgres", Required: true},
	{Key: "password", Label: "Password", Kind: database.FieldPassword, Target: "password", Placeholder: "Password (stored in vault)"},
	{Key: "ssl", Label: "SSL mode", Kind: database.FieldSelect, Target: "ssl", Options: []database.FieldOption{
		{Value: "", Label: "(driver default)"},
		{Value: "disable", Label: "disable"},
		{Value: "prefer", Label: "prefer"},
		{Value: "require", Label: "require"},
		{Value: "verify-ca", Label: "verify-ca"},
		{Value: "verify-full", Label: "verify-full"},
	}},
	{Key: "appname", Label: "Application name", Kind: database.FieldText, Target: "param:application_name", Section: "advanced", Placeholder: "flint"},
	{Key: "timeout", Label: "Connect timeout (s)", Kind: database.FieldNumber, Target: "param:connect_timeout", Section: "advanced", Placeholder: "10"},
	{Key: "dsn", Label: "Connection string (DSN)", Kind: database.FieldText, Target: "dsn", Section: "advanced", Placeholder: "postgresql://user:pass@host:5432/db?sslmode=require", Help: "Overrides fields above (kept out of project files)"},
}

