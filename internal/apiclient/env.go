package apiclient

import (
	"crypto/rand"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Var is one environment variable.
type Var struct {
	Value  string
	Secret bool
}

// Environment is a named variable scope (a Bruno environment file).
type Environment struct {
	Name string
	Vars map[string]Var
}

// SortedNames returns variable names sorted (UI lists).
func (e *Environment) SortedNames() []string {
	var out []string
	for k := range e.Vars {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// Scopes is an ordered variable stack, lowest precedence first:
// process env → local → collection → folder(s) → environment → request.
type Scopes []map[string]string

// Lookup resolves a name through the stack (last wins) then process env.
func (s Scopes) Lookup(name string) (string, bool) {
	for i := len(s) - 1; i >= 0; i-- {
		if v, ok := s[i][name]; ok {
			return v, true
		}
	}
	return "", false
}

// MergeKV converts KV lists (with {{interpolation}} deferred) to a map;
// values are used raw (templating resolves at Prepare time).
func MergeKV(lists ...[]KV) map[string]string {
	out := map[string]string{}
	for _, l := range lists {
		for _, kv := range l {
			if kv.Enabled {
				out[kv.Key] = kv.Value
			}
		}
	}
	return out
}

// EnvToMap converts an Environment to a plain map.
func EnvToMap(e *Environment) map[string]string {
	if e == nil {
		return nil
	}
	out := make(map[string]string, len(e.Vars))
	for k, v := range e.Vars {
		out[k] = v.Value
	}
	return out
}

var templateRe = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)

// ResolveTemplate substitutes {{name}} from scopes (dynamic vars like
// {{$guid}}/$timestamp/$randomInt handled), recursively up to depth 4
// so variables can reference other variables. Unresolved names are left
// in place and reported by MissingVars.
func ResolveTemplate(s string, scopes Scopes) string {
	if !strings.Contains(s, "{{") {
		return s
	}
	for depth := 0; depth < 4; depth++ {
		changed := false
		s = templateRe.ReplaceAllStringFunc(s, func(m string) string {
			name := strings.TrimSpace(templateRe.FindStringSubmatch(m)[1])
			if strings.HasPrefix(name, "$") {
				if dyn, ok := dynamicVar(name); ok {
					changed = true
					return dyn
				}
			}
			if v, ok := scopes.Lookup(name); ok {
				changed = true
				return v
			}
			return m
		})
		if !changed {
			break
		}
	}
	return s
}

// MissingVars lists unresolved {{names}} in s (sorted, deduped).
func MissingVars(s string, scopes Scopes) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range templateRe.FindAllStringSubmatch(s, -1) {
		name := strings.TrimSpace(m[1])
		if strings.HasPrefix(name, "$") {
			if _, ok := dynamicVar(name); ok {
				continue
			}
		}
		if _, ok := scopes.Lookup(name); ok {
			continue
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

func dynamicVar(name string) (string, bool) {
	switch name {
	case "$guid", "$uuid":
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", false
		}
		b[6] = (b[6] & 0x0f) | 0x40
		b[8] = (b[8] & 0x3f) | 0x80
		return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), true
	case "$timestamp":
		return strconv.FormatInt(time.Now().Unix(), 10), true
	case "$randomInt":
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", false
		}
		n := int64(b[0])<<56 | int64(b[1])<<48 | int64(b[2])<<40 | int64(b[3])<<32 |
			int64(b[4])<<24 | int64(b[5])<<16 | int64(b[6])<<8 | int64(b[7])
		if n < 0 {
			n = -n
		}
		return strconv.FormatInt(n%1_000_000_000, 10), true
	case "$randomString":
		const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", false
		}
		out := make([]byte, 16)
		for i, c := range b {
			out[i] = letters[int(c)%len(letters)]
		}
		return string(out), true
	}
	return "", false
}

func contentTypeForSub(sub string) string {
	switch strings.ToLower(sub) {
	case "json":
		return "application/json"
	case "xml":
		return "application/xml"
	case "html":
		return "text/html"
	case "text", "txt":
		return "text/plain"
	case "graphql":
		return "application/json"
	}
	return ""
}

// LooksLikeJSON reports whether s parses as JSON (body formatting).
func LooksLikeJSON(s string) bool {
	t := strings.TrimSpace(s)
	return strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")
}
