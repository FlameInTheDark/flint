package database

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// SecretFunc resolves a profile password reference (vault key or
// env:NAME) to its value. Engines call it during Connect; it is never
// handed to UI code beyond the connection attempt.
type SecretFunc func(ref string) (string, error)

// Capabilities advertises what an engine session can do; the UI enables
// features per flag instead of special-casing engine ids.
type Capabilities struct {
	Schemas      bool // schema-like namespaces exist (vs a single flat DB)
	Views        bool
	Routines     bool
	Indexes      bool
	Transactions bool
	DDL          bool // CREATE TABLE generation for schema objects
	TableEdit    bool // data editor INSERT/UPDATE/DELETE generation
	Explain      bool
}

// EngineDef is a DB-API-like connection factory registered per engine.
type EngineDef struct {
	ID           string
	Name         string
	Category     Category
	DefaultPort  int
	Capabilities Capabilities
	Description  string
	// Form declares the connection-dialog fields for this engine
	// (nil = the generic host/port/db/user/password/SSL form).
	Form []FieldSpec

	// Connect opens a Session (pool) for the profile using the resolved
	// password. It must honor ctx and never include the secret in errors.
	Connect func(ctx context.Context, p Profile, secret SecretFunc) (Session, error)

	// DSN optionally renders the effective connection string for display
	// in the connection dialog (MUST be secret-free). Nil = fields only.
	DSN func(p Profile) string
}

// Session is one opened connection (usually a database/sql pool, or a
// native client pool for document/KV engines). All methods run off the
// UI thread; ctx cancellation aborts in-flight work where the driver
// supports it.
type Session interface {
	Engine() *EngineDef
	Ping(ctx context.Context) error
	// Query runs a read statement (SELECT-like, or a document/KV query in
	// engine syntax) returning at most maxRows rows (maxRows <= 0 = 1000).
	Query(ctx context.Context, text string, maxRows int) (*Result, error)
	// Exec runs a write/DDL statement.
	Exec(ctx context.Context, text string) (*Result, error)
	// Schemas lists schema names (or the single default for flat engines).
	Schemas(ctx context.Context) ([]string, error)
	// Schema introspects one schema (tables/views/columns…).
	Schema(ctx context.Context, schema string) (*SchemaInfo, error)
	// TableDDL renders CREATE TABLE (or the view definition) for one object.
	TableDDL(ctx context.Context, schema, table string) (string, error)
	Close() error
}

// Result is the uniform query outcome rendered by consoles and grids.
type Result struct {
	Columns   []Column
	Rows      [][]Value
	Affected  int64 // rows affected for Exec (DML), -1 unknown
	Tag       string
	Elapsed   time.Duration
	Truncated bool // more rows existed than were returned
	IsQuery   bool
	Statement string // classified statement kind (select/insert/…)
}

// Column describes one result column.
type Column struct {
	Name     string
	Type     string // engine-declared type, "" when unknown
	Nullable bool
}

// Value is one cell: nil (NULL), int64, float64, bool, string, []byte,
// time.Time, or json.RawMessage for document engines.
type Value = any

// StatementKind classifies a SQL/CQL statement's first keyword effect.
type StatementKind string

const (
	StmtSelect StatementKind = "select"
	StmtInsert StatementKind = "insert"
	StmtUpdate StatementKind = "update"
	StmtDelete StatementKind = "delete"
	StmtDDL    StatementKind = "ddl"
	StmtOther  StatementKind = "other"
)

// Classify returns the statement kind of the first meaningful keyword
// (comments/strings skipped). WITH … resolves to the DML keyword that
// follows the CTE list, best-effort.
func Classify(sqlText string) StatementKind {
	kw := firstKeyword(sqlText)
	switch kw {
	case "SELECT", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "PRAGMA", "VALUES":
		return StmtSelect
	case "INSERT", "REPLACE":
		return StmtInsert
	case "UPDATE":
		return StmtUpdate
	case "DELETE":
		return StmtDelete
	case "CREATE", "DROP", "ALTER", "TRUNCATE", "GRANT", "REVOKE", "COMMENT", "RENAME", "VACUUM", "ANALYZE":
		return StmtDDL
	case "WITH":
		rest := afterWith(sqlText)
		switch firstKeyword(rest) {
		case "INSERT":
			return StmtInsert
		case "UPDATE":
			return StmtUpdate
		case "DELETE":
			return StmtDelete
		case "SELECT":
			return StmtSelect
		}
		return StmtOther
	}
	return StmtOther
}

// IsReadOnlyStatement reports whether the statement cannot mutate data
// (used by read-only profile enforcement).
func IsReadOnlyStatement(kind StatementKind) bool { return kind == StmtSelect }

// firstKeyword returns the first SQL keyword outside comments/strings,
// upper-cased ("" when none). Reused by the WITH resolver.
func firstKeyword(s string) string {
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == '-' && i+1 < len(s) && s[i+1] == '-':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == '#':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			i += 2
			for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
				i++
			}
			i = min(len(s), i+2)
		case c == '\'' || c == '"' || c == '`':
			q := c
			i++
			for i < len(s) {
				if s[i] == q {
					if i+1 < len(s) && s[i+1] == q {
						i += 2
						continue
					}
					break
				}
				i++
			}
			i++
		case c == '(' || c == ';':
			i++
		case isSpace(c):
			i++
		case isAlpha(c):
			j := i
			for j < len(s) && isAlpha(s[j]) {
				j++
			}
			return strings.ToUpper(s[i:j])
		default:
			i++
		}
	}
	return ""
}

// afterWith returns the text after a WITH cte list (the main statement).
func afterWith(s string) string {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		case '\'':
			i++
			for i < len(s) && s[i] != '\'' {
				i++
			}
		default:
			if depth == 0 {
				kw := firstKeyword(s[i:])
				if kw == "SELECT" || kw == "INSERT" || kw == "UPDATE" || kw == "DELETE" {
					// Longest match wins: only accept when the keyword
					// starts exactly at i (word boundary check).
					if i == 0 || !isAlpha(s[i-1]) {
						return s[i:]
					}
				}
			}
		}
	}
	return ""
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }
func isAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

// FormatValue renders a cell for grid display (never for SQL generation).
func FormatValue(v Value) string {
	switch t := v.(type) {
	case nil:
		return "NULL"
	case string:
		return t
	case []byte:
		if utf8.Valid(t) && isPrintableText(t) {
			return string(t)
		}
		return fmt.Sprintf("<blob %d bytes>", len(t))
	case bool:
		if t {
			return "true"
		}
		return "false"
	case int64:
		return fmt.Sprintf("%d", t)
	case float64:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%f", t), "0"), ".")
	case time.Time:
		return t.Format("2006-01-02 15:04:05")
	case fmt.Stringer:
		return t.String()
	default:
		return fmt.Sprint(v)
	}
}

// IsNull reports whether a value is SQL NULL.
func IsNull(v Value) bool { return v == nil }

func isPrintableText(b []byte) bool {
	for _, c := range b {
		if c == '\n' || c == '\r' || c == '\t' {
			continue
		}
		if c < 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

// --- schema model ---

// SchemaInfo is one introspected schema (or the default DB for flat
// engines).
type SchemaInfo struct {
	Name      string
	Tables    []TableInfo
	Routines  []RoutineInfo
	Sequences []SequenceInfo
}

// SequenceInfo is a database sequence (PostgreSQL et al.).
type SequenceInfo struct {
	Name string
	Type string // element type ("integer", "bigint", …), "" unknown
}

// TableInfo is a table, view or materialized view.
type TableInfo struct {
	Schema  string
	Name    string
	Kind    string // table|view|materialized view|foreign table
	Columns []ColumnInfo
	Indexes []IndexInfo
	Comment string
	TTL     int64 // key-value engines: seconds to expiry (-1 = none, 0 = unknown)
}

// KeyDetail is a typed snapshot of one key-value key (Redis), returned
// by KeyValueSession implementations so the key viewer can render
// per-type structure instead of a flattened result grid.
type KeyDetail struct {
	Type  string // string|hash|list|set|zset|stream|none
	TTL   int64  // seconds to expiry; -1 = no expiry, -2 = missing
	Size  int64  // bytes (MEMORY USAGE); -1 = unknown
	Count int64  // elements (string: byte length); -1 = unknown
	Str   string // string value (Type == "string")
	// Pairs are hash field/value or zset member/score rows.
	Pairs [][2]string
	// Elems are list elements in order or set members.
	Elems []string
	// Stream entries in ID order (Type == "stream").
	Stream []StreamEntry
}

// StreamEntry is one stream message: an ID plus ordered field/value pairs.
type StreamEntry struct {
	ID     string
	Fields [][2]string
}

// KeyValueSession is implemented by key-value engines (Redis) that can
// return a typed key snapshot for the key viewer.
type KeyValueSession interface {
	Session
	KeyDetail(ctx context.Context, schema, key string) (*KeyDetail, error)
}

// ColumnInfo is one column definition.
type ColumnInfo struct {
	Name     string
	Type     string // full declared type (e.g. "character varying(255)")
	Nullable bool
	Default  string
	PK       bool
	FKRef    string // "other_table(col)" when part of a foreign key
}

// IndexInfo is one index definition.
type IndexInfo struct {
	Name    string
	Columns []string
	Unique  bool
	Primary bool
}

// RoutineInfo is a stored procedure/function.
type RoutineInfo struct {
	Schema string
	Name   string
	Kind   string // procedure|function
	Args   string
	Return string
}
