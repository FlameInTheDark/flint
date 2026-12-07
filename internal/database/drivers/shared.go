package drivers

import (
	"database/sql"
	"strings"
	"time"
)

// configurePool caps pool sizes: a desktop tool holds a handful of
// connections per profile, and idle conns should not linger forever.
func configurePool(db *sql.DB) {
	db.SetMaxOpenConns(5)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(30 * time.Minute)
}

// scanStrings drains a single-string-column result set.
func scanStrings(rows *sql.Rows) ([]string, error) {
	defer rows.Close()
	return scanStringsErr(rows, nil)
}

func scanStringsErr(rows *sql.Rows, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// parseParenList extracts the comma-separated identifiers inside the
// last parenthesised group of a definition (indexdef column lists).
func parseParenList(def string) []string {
	open := strings.LastIndex(def, "(")
	closeIdx := strings.LastIndex(def, ")")
	if open < 0 || closeIdx < open {
		return nil
	}
	inner := def[open+1 : closeIdx]
	var out []string
	for _, part := range strings.Split(inner, ",") {
		p := strings.TrimSpace(strings.Trim(part, `"`+"`"+`[]`))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// nullString converts a nullable scan target to "".
func nullString(s sql.NullString) string {
	if !s.Valid {
		return ""
	}
	return s.String
}
