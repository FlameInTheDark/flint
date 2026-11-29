package editor

import (
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// FindState is the workspace's in-file search state.
type FindState struct {
	Query   string
	Matches [][2]int // sorted, non-overlapping buffer byte ranges; treat as immutable
	Current int      // index into Matches (-1 = none)
}

// FindMatches returns case-insensitive literal matches as original byte ranges.
func FindMatches(text, query string) [][2]int {
	if query == "" {
		return nil
	}
	// Lowercasing Unicode can change byte lengths (İ -> i), invalidating
	// every subsequent caret/highlight offset. Regex folding preserves the
	// original offsets and agrees with project search. Keep the cheap string
	// path for ASCII source, where byte positions cannot change.
	nonASCII := func(r rune) bool { return r >= utf8.RuneSelf }
	if strings.IndexFunc(text, nonASCII) >= 0 || strings.IndexFunc(query, nonASCII) >= 0 {
		re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(query))
		if err != nil {
			return nil
		}
		matches := re.FindAllStringIndex(text, -1)
		if len(matches) == 0 {
			return nil
		}
		out := make([][2]int, len(matches))
		for i, match := range matches {
			out[i] = [2]int{match[0], match[1]}
		}
		return out
	}
	lower, q := strings.ToLower(text), strings.ToLower(query)
	var out [][2]int
	for i := 0; i+len(q) <= len(lower); {
		at := strings.Index(lower[i:], q)
		if at < 0 {
			break
		}
		start := i + at
		out = append(out, [2]int{start, start + len(q)})
		i = start + len(q)
	}
	return out
}

// MatchesOnLine returns a read-only view of matches intersecting the half-open
// line range. Binary search bounds per-row work by O(log(matches) + visible
// matches), rather than scanning and copying the entire document's match list
// for every painted row.
func (f *FindState) MatchesOnLine(lineStart, lineEnd int) [][2]int {
	if lineEnd <= lineStart {
		return nil
	}
	start := sort.Search(len(f.Matches), func(i int) bool { return f.Matches[i][1] > lineStart })
	end := start
	for end < len(f.Matches) && f.Matches[end][0] < lineEnd {
		end++
	}
	if start == end {
		return nil
	}
	return f.Matches[start:end:end]
}
