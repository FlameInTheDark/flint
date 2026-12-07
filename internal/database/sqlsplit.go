package database

import "strings"

// SplitStatements splits a SQL script into statements on the current
// terminator (semicolon by default, changed by MySQL DELIMITER
// directives), respecting single/double/backtick-quoted text and
// PostgreSQL dollar-quoting ($tag$…$tag$). Line comments ("--" and
// "#") are dropped so engines without "#" comments (PostgreSQL,
// SQLite) never see them; block comments are kept (every engine
// accepts them, and MySQL executes /*! … */ conditional comments).
// Empty/comment-only fragments are dropped.
func SplitStatements(script string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" && !commentOnly(s) {
			out = append(out, s)
		}
		cur.Reset()
	}

	delimiter := ";"
	i := 0
	atLineStart := true
	for i < len(script) {
		// MySQL DELIMITER <token> on its own line switches terminator.
		if atLineStart && matchFold(script, i, "DELIMITER") &&
			(i+9 >= len(script) || script[i+9] == ' ' || script[i+9] == '\t') {
			rest := script[i+9:]
			nl := strings.IndexByte(rest, '\n')
			line := rest
			if nl >= 0 {
				line = rest[:nl]
			}
			if fields := strings.Fields(line); len(fields) > 0 {
				delimiter = fields[0]
			}
			if nl < 0 {
				break
			}
			i += 9 + nl + 1
			atLineStart = true
			continue
		}

		if strings.HasPrefix(script[i:], delimiter) {
			flush()
			i += len(delimiter)
			atLineStart = false
			continue
		}

		c := script[i]
		switch {
		case c == '-' && i+1 < len(script) && script[i+1] == '-':
			// Line comments are dropped (not copied into the statement):
			// "#" comments in particular are a syntax error on engines
			// that don't support them.
			for i < len(script) && script[i] != '\n' {
				i++
			}
		case c == '#' && delimiter != "#":
			for i < len(script) && script[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(script) && script[i+1] == '*':
			cur.WriteString("/*")
			i += 2
			for i+1 < len(script) && !(script[i] == '*' && script[i+1] == '/') {
				cur.WriteByte(script[i])
				i++
			}
			if i+1 < len(script) {
				cur.WriteString("*/")
				i += 2
			} else {
				i = len(script)
			}
		case c == '\'' || c == '"' || c == '`':
			q := c
			cur.WriteByte(c)
			i++
			for i < len(script) {
				cur.WriteByte(script[i])
				if script[i] == q {
					if i+1 < len(script) && script[i+1] == q {
						cur.WriteByte(script[i+1])
						i += 2
						continue
					}
					i++
					break
				}
				if script[i] == '\\' && q == '\'' && i+1 < len(script) {
					cur.WriteByte(script[i+1])
					i += 2
					continue
				}
				i++
			}
		case c == '$':
			if tag, ok := dollarTag(script[i:]); ok {
				rest := script[i+len(tag):]
				end := strings.Index(rest, tag)
				if end < 0 {
					cur.WriteString(script[i:])
					i = len(script)
				} else {
					total := i + len(tag) + end + len(tag)
					cur.WriteString(script[i:total])
					i = total
				}
			} else {
				cur.WriteByte(c)
				i++
			}
		default:
			cur.WriteByte(c)
			i++
		}
		atLineStart = c == '\n'
	}
	flush()
	return out
}

func matchFold(s string, i int, kw string) bool {
	if i+len(kw) > len(s) {
		return false
	}
	return strings.EqualFold(s[i:i+len(kw)], kw)
}

// dollarTag returns the opening dollar-quote tag ("$$", "$func$", …).
func dollarTag(s string) (string, bool) {
	if len(s) < 2 || s[0] != '$' {
		return "", false
	}
	j := 1
	for j < len(s) && (isAlpha(s[j]) || (s[j] >= '0' && s[j] <= '9')) {
		j++
	}
	if j >= len(s) || s[j] != '$' {
		return "", false
	}
	if j > 1 && s[1] >= '0' && s[1] <= '9' {
		return "", false
	}
	return s[:j+1], true
}

// commentOnly reports whether a fragment is only whitespace/comments.
func commentOnly(s string) bool {
	rest := strings.TrimSpace(s)
	for rest != "" {
		switch {
		case strings.HasPrefix(rest, "--"), strings.HasPrefix(rest, "#"):
			nl := strings.IndexByte(rest, '\n')
			if nl < 0 {
				return true
			}
			rest = strings.TrimSpace(rest[nl+1:])
		case strings.HasPrefix(rest, "/*"):
			end := strings.Index(rest, "*/")
			if end < 0 {
				return true
			}
			rest = strings.TrimSpace(rest[end+2:])
		default:
			return false
		}
	}
	return true
}
