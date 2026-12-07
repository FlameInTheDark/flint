package drivers

import (
	"context"
	"crypto/tls"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/FlameInTheDark/flint/internal/database"

	"github.com/ClickHouse/clickhouse-go/v2"
)

func init() {
	database.RegisterEngine(database.EngineDef{
		ID:           "clickhouse",
		Name:         "ClickHouse",
		Category:     database.CategorySQL,
		DefaultPort:  9000,
		Description:  "ClickHouse analytics (native protocol; read-mostly)",
		Capabilities: database.Capabilities{Schemas: true, Views: true, Routines: false, Indexes: false, Transactions: false, DDL: true, TableEdit: false, Explain: true},
		Form: clickhouseForm,
		Connect:      connectClickHouse,
	})
}

func connectClickHouse(ctx context.Context, p database.Profile, secret database.SecretFunc) (database.Session, error) {
	password, err := secret(p.PasswordRef)
	if err != nil {
		return nil, err
	}
	user := p.User
	if user == "" {
		user = "default"
	}
	opts := &clickhouse.Options{
		Addr:        []string{fmt.Sprintf("%s:%d", p.Host, portOr(p.Port, 9000))},
		Auth:        clickhouse.Auth{Database: p.Database, Username: user, Password: password},
		Protocol:    clickhouse.Native,
		DialTimeout: 10 * time.Second,
	}
	if p.Params["protocol"] == "http" {
		opts.Protocol = clickhouse.HTTP
	}
	if p.SSLMode == "require" || p.SSLMode == "verify-full" {
		opts.TLS = &tls.Config{InsecureSkipVerify: p.SSLMode == "require", MinVersion: tls.VersionTLS12}
	}
	for k, v := range p.Params {
		if k == "protocol" || k == "tls" {
			continue
		}
		opts.Settings[k] = v
	}
	db := clickhouse.OpenDB(opts)
	configurePool(db)
	def := database.EngineByID("clickhouse")
	return &database.SQLSession{Def: def, Profile: p, DB: db, Dialect: chDialect{}}, nil
}

type chDialect struct{}

func (chDialect) QuoteIdent(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "\\`") + "`"
}

func (chDialect) QualifiedName(schema, table string) string {
	if schema == "" {
		return chDialect{}.QuoteIdent(table)
	}
	return chDialect{}.QuoteIdent(schema) + "." + chDialect{}.QuoteIdent(table)
}

func (chDialect) Paginate(query string, limit, offset int) string {
	q := strings.TrimSuffix(strings.TrimSpace(query), ";")
	return fmt.Sprintf("%s LIMIT %d OFFSET %d", q, limit, offset)
}

func (chDialect) Schemas(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SHOW DATABASES`)
	if err != nil {
		return nil, err
	}
	return scanStrings(rows)
}

func (chDialect) Schema(ctx context.Context, db *sql.DB, schema string) (*database.SchemaInfo, error) {
	info := &database.SchemaInfo{Name: schema}
	rows, err := db.QueryContext(ctx, `
		SELECT name, engine FROM system.tables WHERE database = ? ORDER BY name`, schema)
	if err != nil {
		return nil, err
	}
	type tn struct{ name, engine string }
	var tables []tn
	for rows.Next() {
		var t tn
		if err := rows.Scan(&t.name, &t.engine); err != nil {
			rows.Close()
			return nil, err
		}
		tables = append(tables, t)
	}
	rows.Close()
	for _, t := range tables {
		kind := "table"
		if strings.Contains(strings.ToLower(t.engine), "view") {
			kind = "view"
		}
		ti, err := chTableInfo(ctx, db, schema, t.name, kind)
		if err != nil {
			return nil, err
		}
		info.Tables = append(info.Tables, ti)
	}
	return info, nil
}

func chTableInfo(ctx context.Context, db *sql.DB, schema, table, kind string) (database.TableInfo, error) {
	ti := database.TableInfo{Schema: schema, Name: table, Kind: kind}
	rows, err := db.QueryContext(ctx, `
		SELECT name, type FROM system.columns WHERE database = ? AND table = ? ORDER BY position`, schema, table)
	if err != nil {
		return ti, err
	}
	for rows.Next() {
		var c database.ColumnInfo
		if err := rows.Scan(&c.Name, &c.Type); err != nil {
			rows.Close()
			return ti, err
		}
		c.Nullable = strings.HasPrefix(c.Type, "Nullable(")
		ti.Columns = append(ti.Columns, c)
	}
	rows.Close()
	// Primary key expression from system.tables: "a, b" inside parens or a bare name.
	var pkExpr string
	err = db.QueryRowContext(ctx, `SELECT primary_key FROM system.tables WHERE database = ? AND table = ?`, schema, table).Scan(&pkExpr)
	if err == nil && pkExpr != "" {
		pks := parseParenList(pkExpr)
		if len(pks) == 0 && !strings.Contains(pkExpr, "(") {
			pks = []string{strings.TrimSpace(pkExpr)}
		}
		for i := range ti.Columns {
			for _, pk := range pks {
				if ti.Columns[i].Name == strings.Trim(pk, "`\"") {
					ti.Columns[i].PK = true
				}
			}
		}
	}
	return ti, nil
}

func (chDialect) TableDDL(ctx context.Context, db *sql.DB, schema, table string) (string, error) {
	var name, create string
	q := "SHOW CREATE TABLE " + chDialect{}.QualifiedName(schema, table)
	err := db.QueryRowContext(ctx, q).Scan(&name, &create)
	if err == nil && create != "" {
		return create, nil
	}
	ti, err := chTableInfo(ctx, db, schema, table, "table")
	if err != nil {
		return "", err
	}
	return database.GenerateCreateTable(chDialect{}, ti), nil
}

var clickhouseForm = []database.FieldSpec{
	{Key: "host", Label: "Host", Kind: database.FieldText, Target: "host", Placeholder: "localhost", Required: true},
	{Key: "port", Label: "Port", Kind: database.FieldNumber, Target: "port", Default: "9000", Help: "9000 native · 8123 HTTP · 8443 HTTPS"},
	{Key: "database", Label: "Database", Kind: database.FieldText, Target: "database", Placeholder: "default"},
	{Key: "user", Label: "User", Kind: database.FieldText, Target: "user", Placeholder: "default"},
	{Key: "password", Label: "Password", Kind: database.FieldPassword, Target: "password", Placeholder: "Password (stored in vault)"},
	{Key: "protocol", Label: "Protocol", Kind: database.FieldSelect, Target: "param:protocol", Section: "advanced", Options: []database.FieldOption{
		{Value: "", Label: "native (9000)"},
		{Value: "http", Label: "HTTP (8123/8443)"},
	}},
	{Key: "ssl", Label: "Secure (TLS)", Kind: database.FieldSelect, Target: "ssl", Section: "advanced", Options: []database.FieldOption{
		{Value: "", Label: "(off)"},
		{Value: "require", Label: "require (skip verify)"},
		{Value: "verify-full", Label: "verify-full"},
	}},
	{Key: "maxtime", Label: "Max execution time (s)", Kind: database.FieldNumber, Target: "param:max_execution_time", Section: "advanced", Placeholder: "60"},
}

