package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Dialect is the per-engine SQL surface the generic session needs:
// quoting, pagination and introspection. Implementations live with
// their drivers (database/drivers/<engine>).
type Dialect interface {
	// QuoteIdent quotes one identifier part (table/column name).
	QuoteIdent(name string) string
	// QualifiedName renders schema.table honoring a possibly-empty schema.
	QualifiedName(schema, table string) string
	// Paginate wraps query with a row limit/offset (server-side).
	Paginate(query string, limit, offset int) string
	// Schemas lists schema names.
	Schemas(ctx context.Context, db *sql.DB) ([]string, error)
	// Schema introspects one schema fully.
	Schema(ctx context.Context, db *sql.DB, schema string) (*SchemaInfo, error)
	// TableDDL renders the object definition.
	TableDDL(ctx context.Context, db *sql.DB, schema, table string) (string, error)
}

// SQLSession is the shared database/sql-backed Session: query/exec with
// row caps, statement classification and read-only enforcement live here
// once; engines differ only in driver, DSN and Dialect.
type SQLSession struct {
	Def     *EngineDef
	Profile Profile
	DB      *sql.DB
	Dialect Dialect
}

var _ Session = (*SQLSession)(nil)

const defaultMaxRows = 1000

func (s *SQLSession) Engine() *EngineDef { return s.Def }

func (s *SQLSession) Ping(ctx context.Context) error { return s.DB.PingContext(ctx) }

func (s *SQLSession) Close() error { return s.DB.Close() }

func (s *SQLSession) Schemas(ctx context.Context) ([]string, error) {
	return s.Dialect.Schemas(ctx, s.DB)
}

func (s *SQLSession) Schema(ctx context.Context, schema string) (*SchemaInfo, error) {
	return s.Dialect.Schema(ctx, s.DB, schema)
}

func (s *SQLSession) TableDDL(ctx context.Context, schema, table string) (string, error) {
	return s.Dialect.TableDDL(ctx, s.DB, schema, table)
}

// Query runs a SELECT-like statement, capping rows at maxRows (+1 probe
// for the truncation flag).
func (s *SQLSession) Query(ctx context.Context, text string, maxRows int) (*Result, error) {
	if maxRows <= 0 {
		maxRows = defaultMaxRows
	}
	kind := Classify(text)
	if s.Profile.ReadOnly && !IsReadOnlyStatement(kind) {
		return nil, fmt.Errorf("profile %q is read-only: %s statements are rejected", s.Profile.DisplayName(), kind)
	}
	start := time.Now()
	rows, err := s.DB.QueryContext(ctx, text)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	res, err := scanRows(rows, maxRows)
	if err != nil {
		return nil, err
	}
	res.Elapsed = time.Since(start)
	res.Statement = string(kind)
	res.IsQuery = true
	return res, nil
}

// Exec runs a write/DDL statement. Statements that return rows
// (INSERT … RETURNING) are detected and scanned like a query.
func (s *SQLSession) Exec(ctx context.Context, text string) (*Result, error) {
	kind := Classify(text)
	if s.Profile.ReadOnly && !IsReadOnlyStatement(kind) && kind != StmtSelect {
		return nil, fmt.Errorf("profile %q is read-only: %s statements are rejected", s.Profile.DisplayName(), kind)
	}
	start := time.Now()
	if returnsRows(text) {
		rows, err := s.DB.QueryContext(ctx, text)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		res, err := scanRows(rows, defaultMaxRows)
		if err != nil {
			return nil, err
		}
		res.Elapsed = time.Since(start)
		res.Statement = string(kind)
		res.IsQuery = true
		return res, nil
	}
	r, err := s.DB.ExecContext(ctx, text)
	if err != nil {
		return nil, err
	}
	affected, _ := r.RowsAffected()
	res := &Result{
		Affected:  affected,
		Elapsed:   time.Since(start),
		Statement: string(kind),
	}
	if lt, err := r.LastInsertId(); err == nil && lt != 0 {
		res.Tag = fmt.Sprintf("last insert id %d", lt)
	}
	return res, nil
}

func returnsRows(sqlText string) bool {
	up := strings.ToUpper(sqlText)
	return strings.Contains(up, " RETURNING ") || strings.HasSuffix(strings.TrimSpace(up), "RETURNING")
}

// scanRows drains up to maxRows+1 rows.
func scanRows(rows *sql.Rows, maxRows int) (*Result, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	res := &Result{Affected: -1}
	for i, name := range cols {
		c := Column{Name: name}
		if i < len(types) {
			if decl := types[i].DatabaseTypeName(); decl != "" {
				c.Type = decl
			}
			if nullable, ok := types[i].Nullable(); ok {
				c.Nullable = nullable
			}
		}
		res.Columns = append(res.Columns, c)
	}
	holders := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range holders {
		ptrs[i] = &holders[i]
	}
	for rows.Next() {
		if len(res.Rows) >= maxRows {
			res.Truncated = true
			break
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make([]Value, len(cols))
		for i, h := range holders {
			switch v := h.(type) {
			case nil:
				row[i] = nil
			case []byte:
				// Copy: database/sql reuses scan buffers via drivers, and
				// callers keep rows past the next Scan.
				row[i] = append([]byte(nil), v...)
			default:
				row[i] = v
			}
		}
		res.Rows = append(res.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return res, nil
}

// GenerateCreateTable renders a CREATE TABLE statement from metadata —
// the shared DDL path for dialects without a native SHOW CREATE.
func GenerateCreateTable(d Dialect, t TableInfo) string {
	var b strings.Builder
	b.WriteString("CREATE TABLE ")
	b.WriteString(d.QualifiedName(t.Schema, t.Name))
	b.WriteString(" (\n")
	var cols []string
	var pks []string
	for _, c := range t.Columns {
		line := "    " + d.QuoteIdent(c.Name) + " " + c.Type
		if !c.Nullable {
			line += " NOT NULL"
		}
		if c.Default != "" {
			line += " DEFAULT " + c.Default
		}
		cols = append(cols, line)
		if c.PK {
			pks = append(pks, d.QuoteIdent(c.Name))
		}
	}
	if len(pks) > 0 {
		cols = append(cols, "    PRIMARY KEY ("+strings.Join(pks, ", ")+")")
	}
	for _, c := range t.Columns {
		if c.FKRef != "" {
			cols = append(cols, "    -- FK "+d.QuoteIdent(c.Name)+" → "+c.FKRef)
		}
	}
	b.WriteString(strings.Join(cols, ",\n"))
	b.WriteString("\n)")
	return b.String()
}
