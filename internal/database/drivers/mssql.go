package drivers

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/FlameInTheDark/flint/internal/database"

	_ "github.com/microsoft/go-mssqldb"
)

func init() {
	database.RegisterEngine(database.EngineDef{
		ID:           "sqlserver",
		Name:         "SQL Server",
		Category:     database.CategorySQL,
		DefaultPort:  1433,
		Description:  "Microsoft SQL Server (and Azure SQL)",
		Capabilities: database.Capabilities{Schemas: true, Views: true, Routines: true, Indexes: true, Transactions: true, DDL: true, TableEdit: true, Explain: true},
		Form: sqlserverForm,
		Connect:      connectMSSQL,
	})
}

func connectMSSQL(ctx context.Context, p database.Profile, secret database.SecretFunc) (database.Session, error) {
	password, err := secret(p.PasswordRef)
	if err != nil {
		return nil, err
	}
	dsn := p.DSN
	if dsn == "" {
		u := &url.URL{Scheme: "sqlserver"}
		if p.User != "" {
			u.User = url.UserPassword(p.User, password)
		}
		u.Host = fmt.Sprintf("%s:%d", p.Host, portOr(p.Port, 1433))
		q := url.Values{}
		if p.Database != "" {
			q.Set("database", p.Database)
		}
		if p.SSLMode == "require" || p.SSLMode == "verify-full" {
			q.Set("encrypt", "true")
		}
		if p.SSLMode == "disable" {
			q.Set("encrypt", "false")
		}
		for k, v := range p.Params {
			q.Set(k, v)
		}
		u.RawQuery = q.Encode()
		dsn = u.String()
	}
	db, err := sql.Open("sqlserver", dsn)
	if err != nil {
		return nil, err
	}
	configurePool(db)
	def := database.EngineByID("sqlserver")
	return &database.SQLSession{Def: def, Profile: p, DB: db, Dialect: msDialect{}}, nil
}

type msDialect struct{}

func (msDialect) QuoteIdent(name string) string {
	return "[" + strings.ReplaceAll(name, "]", "]]") + "]"
}

func (msDialect) QualifiedName(schema, table string) string {
	if schema == "" {
		return msDialect{}.QuoteIdent(table)
	}
	return msDialect{}.QuoteIdent(schema) + "." + msDialect{}.QuoteIdent(table)
}

func (msDialect) Paginate(query string, limit, offset int) string {
	q := strings.TrimSuffix(strings.TrimSpace(query), ";")
	return fmt.Sprintf("SELECT * FROM (%s) AS _flint_page ORDER BY (SELECT NULL) OFFSET %d ROWS FETCH NEXT %d ROWS ONLY", q, offset, limit)
}

func (msDialect) Schemas(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT name FROM sys.schemas
		WHERE name NOT IN ('sys','INFORMATION_SCHEMA','guest','db_owner','db_accessadmin','db_securityadmin','db_ddladmin','db_backupoperator','db_owner','db_datareader','db_datawriter','db_denydatareader','db_denydatawriter')
		ORDER BY name`)
	if err != nil {
		return nil, err
	}
	return scanStrings(rows)
}

func (msDialect) Schema(ctx context.Context, db *sql.DB, schema string) (*database.SchemaInfo, error) {
	info := &database.SchemaInfo{Name: schema}
	rows, err := db.QueryContext(ctx, `
		SELECT t.name, 'table' FROM sys.tables t JOIN sys.schemas s ON s.schema_id = t.schema_id WHERE s.name = @p1
		UNION ALL
		SELECT v.name, 'view' FROM sys.views v JOIN sys.schemas s ON s.schema_id = v.schema_id WHERE s.name = @p1
		ORDER BY 1`, sql.Named("p1", schema))
	if err != nil {
		// Named-argument + UNION ordering quirks: fall back to two queries.
		return msSchemaFallback(ctx, db, schema)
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
		ti, err := msTableInfo(ctx, db, schema, t.name, t.kind)
		if err != nil {
			return nil, err
		}
		info.Tables = append(info.Tables, ti)
	}
	rrows, err := db.QueryContext(ctx, `
		SELECT r.name, 'procedure', '' FROM sys.procedures r JOIN sys.schemas s ON s.schema_id = r.schema_id WHERE s.name = @p1
		UNION ALL
		SELECT r.name, 'function', o.type_desc FROM sys.objects r JOIN sys.schemas s ON s.schema_id = r.schema_id
		LEFT JOIN sys.objects o ON o.object_id = r.object_id WHERE s.name = @p1 AND r.type IN ('FN','IF','TF','FS','FT')
		ORDER BY 1`, sql.Named("p1", schema))
	if err == nil {
		defer rrows.Close()
		for rrows.Next() {
			var r database.RoutineInfo
			r.Schema = schema
			if err := rrows.Scan(&r.Name, &r.Kind, &r.Return); err == nil {
				info.Routines = append(info.Routines, r)
			}
		}
	}
	return info, nil
}

func msSchemaFallback(ctx context.Context, db *sql.DB, schema string) (*database.SchemaInfo, error) {
	info := &database.SchemaInfo{Name: schema}
	for _, q := range []string{
		`SELECT t.name FROM sys.tables t JOIN sys.schemas s ON s.schema_id=t.schema_id WHERE s.name=@p1 ORDER BY 1`,
		`SELECT v.name FROM sys.views v JOIN sys.schemas s ON s.schema_id=v.schema_id WHERE s.name=@p1 ORDER BY 1`,
	} {
		kind := "table"
		if strings.Contains(q, "sys.views") {
			kind = "view"
		}
		rows, err := db.QueryContext(ctx, q, sql.Named("p1", schema))
		if err != nil {
			return nil, err
		}
		var names []string
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err == nil {
				names = append(names, n)
			}
		}
		rows.Close()
		for _, n := range names {
			ti, err := msTableInfo(ctx, db, schema, n, kind)
			if err != nil {
				return nil, err
			}
			info.Tables = append(info.Tables, ti)
		}
	}
	return info, nil
}

func msTableInfo(ctx context.Context, db *sql.DB, schema, table, kind string) (database.TableInfo, error) {
	ti := database.TableInfo{Schema: schema, Name: table, Kind: kind}
	rows, err := db.QueryContext(ctx, `
		SELECT c.name, t.name, c.max_length, c.precision, c.scale, c.is_nullable
		FROM sys.columns c
		JOIN sys.tables t ON t.object_id = c.object_id
		JOIN sys.schemas s ON s.schema_id = t.schema_id
		JOIN sys.types t2 ON t2.user_type_id = c.user_type_id
		WHERE s.name = @p1 AND t.name = @p2 ORDER BY c.column_id`, sql.Named("p1", schema), sql.Named("p2", table))
	if err == nil {
		for rows.Next() {
			var c database.ColumnInfo
			var typeName string
			var maxLen, prec, scale int
			var nullable bool
			if err := rows.Scan(&c.Name, &typeName, &maxLen, &prec, &scale, &nullable); err != nil {
				rows.Close()
				return ti, err
			}
			c.Type = formatMSType(typeName, maxLen, prec, scale)
			c.Nullable = nullable
			ti.Columns = append(ti.Columns, c)
		}
		rows.Close()
	} else {
		// Views have no sys.tables rows; columns via sys.objects.
		rows, err = db.QueryContext(ctx, `
			SELECT c.name, ty.name, c.max_length, c.precision, c.scale, c.is_nullable
			FROM sys.columns c
			JOIN sys.objects o ON o.object_id = c.object_id
			JOIN sys.schemas s ON s.schema_id = o.schema_id
			JOIN sys.types ty ON ty.user_type_id = c.user_type_id
			WHERE s.name = @p1 AND o.name = @p2 ORDER BY c.column_id`, sql.Named("p1", schema), sql.Named("p2", table))
		if err != nil {
			return ti, err
		}
		for rows.Next() {
			var c database.ColumnInfo
			var typeName string
			var maxLen, prec, scale int
			var nullable bool
			if err := rows.Scan(&c.Name, &typeName, &maxLen, &prec, &scale, &nullable); err != nil {
				rows.Close()
				return ti, err
			}
			c.Type = formatMSType(typeName, maxLen, prec, scale)
			c.Nullable = nullable
			ti.Columns = append(ti.Columns, c)
		}
		rows.Close()
	}

	pkRows, err := db.QueryContext(ctx, `
		SELECT c.name FROM sys.indexes i
		JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
		JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
		JOIN sys.schemas s ON s.schema_id = i.schema_id
		WHERE i.is_primary_key = 1 AND s.name = @p1 AND i.object_id = OBJECT_ID(@p3)`, sql.Named("p1", schema), sql.Named("p2", table), sql.Named("p3", msDialect{}.QualifiedName(schema, table)))
	if err == nil {
		pks, _ := scanStringsErr(pkRows, nil)
		for i := range ti.Columns {
			for _, pk := range pks {
				if ti.Columns[i].Name == pk {
					ti.Columns[i].PK = true
				}
			}
		}
	}

	fkRows, err := db.QueryContext(ctx, `
		SELECT c.name, rt.name + '(' + rc.name + ')'
		FROM sys.foreign_keys fk
		JOIN sys.foreign_key_columns fkc ON fkc.constraint_object_id = fk.object_id
		JOIN sys.columns c ON c.object_id = fkc.parent_object_id AND c.column_id = fkc.parent_column_id
		JOIN sys.tables rt ON rt.object_id = fkc.referenced_object_id
		JOIN sys.columns rc ON rc.object_id = fkc.referenced_object_id AND rc.column_id = fkc.referenced_column_id
		WHERE fk.parent_object_id = OBJECT_ID(@p1)`, sql.Named("p1", msDialect{}.QualifiedName(schema, table)))
	if err == nil {
		ref := map[string]string{}
		for fkRows.Next() {
			var col, target string
			if err := fkRows.Scan(&col, &target); err == nil {
				ref[col] = target
			}
		}
		fkRows.Close()
		for i := range ti.Columns {
			if target, ok := ref[ti.Columns[i].Name]; ok {
				ti.Columns[i].FKRef = target
			}
		}
	}
	return ti, nil
}

func formatMSType(name string, maxLen, prec, scale int) string {
	switch name {
	case "varchar", "char", "nvarchar", "nchar", "binary", "varbinary":
		if maxLen == -1 {
			return name + "(max)"
		}
		n := maxLen
		if strings.Contains(name, "nvarchar") || strings.Contains(name, "nchar") {
			n = maxLen / 2
		}
		return name + "(" + strconv.Itoa(n) + ")"
	case "decimal", "numeric":
		return name + "(" + strconv.Itoa(prec) + "," + strconv.Itoa(scale) + ")"
	}
	return name
}

func (msDialect) TableDDL(ctx context.Context, db *sql.DB, schema, table string) (string, error) {
	var def string
	err := db.QueryRowContext(ctx, `SELECT definition FROM sys.sql_modules WHERE object_id = OBJECT_ID(@p1)`, sql.Named("p1", msDialect{}.QualifiedName(schema, table))).Scan(&def)
	if err == nil && def != "" {
		return strings.TrimSpace(def), nil
	}
	ti, err := msTableInfo(ctx, db, schema, table, "table")
	if err != nil {
		return "", err
	}
	return database.GenerateCreateTable(msDialect{}, ti), nil
}

var sqlserverForm = []database.FieldSpec{
	{Key: "host", Label: "Host", Kind: database.FieldText, Target: "host", Placeholder: "localhost", Required: true},
	{Key: "port", Label: "Port", Kind: database.FieldNumber, Target: "port", Default: "1433"},
	{Key: "database", Label: "Database", Kind: database.FieldText, Target: "database", Placeholder: "appdb"},
	{Key: "user", Label: "User", Kind: database.FieldText, Target: "user", Placeholder: "sa", Required: true},
	{Key: "password", Label: "Password", Kind: database.FieldPassword, Target: "password", Placeholder: "Password (stored in vault)"},
	{Key: "ssl", Label: "Encrypt (TLS)", Kind: database.FieldSelect, Target: "ssl", Options: []database.FieldOption{
		{Value: "", Label: "(driver default)"},
		{Value: "disable", Label: "disable"},
		{Value: "require", Label: "require"},
	}},
	{Key: "instance", Label: "Instance name", Kind: database.FieldText, Target: "param:instance", Section: "advanced", Placeholder: "SQLEXPRESS"},
	{Key: "timeout", Label: "Connection timeout (s)", Kind: database.FieldNumber, Target: "param:connection timeout", Section: "advanced", Placeholder: "30"},
	{Key: "dsn", Label: "Connection string (DSN)", Kind: database.FieldText, Target: "dsn", Section: "advanced", Placeholder: "sqlserver://user:pass@host:1433?database=db", Help: "Overrides fields above (kept out of project files)"},
}

