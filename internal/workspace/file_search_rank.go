package workspace

import (
	"container/heap"
	"path/filepath"
	"sort"
	"strings"
)

const maxVisibleFiles = 200

type fileMatcher struct {
	query string
	runes []rune
}

func newFileMatcher(query string) fileMatcher {
	query = strings.ToLower(strings.TrimSpace(query))
	return fileMatcher{query: query, runes: []rune(query)}
}

func fileSearchScore(path, query string) (int, bool) {
	return newFileMatcher(query).score(strings.ToLower(path))
}

// score receives a normalized path; the query is normalized once per scan.
func (m fileMatcher) score(path string) (int, bool) {
	query := m.query
	if query == "" {
		return len(path), true
	}
	name := filepath.Base(path)
	if strings.HasPrefix(name, query) {
		return len(name) - len(query), true
	}
	if at := strings.Index(name, query); at >= 0 {
		return 100 + at, true
	}
	if at := strings.Index(path, query); at >= 0 {
		return 200 + at, true
	}
	at, gaps := 0, 0
	for _, r := range path {
		if at < len(m.runes) && r == m.runes[at] {
			at++
		} else if at > 0 && at < len(m.runes) {
			gaps++
		}
	}
	if at == len(m.runes) {
		return 500 + gaps, true
	}
	return 0, false
}

// Files is an immutable snapshot after publication by the indexing job. Cache
// both normalized keys and the ranked result; pointer/length changes invalidate
// it when indexing completes (including replacement with an equally long list).
type fileSearchRanking struct {
	files   []projectFile
	keys    []string
	query   string
	valid   bool
	visible []projectFile
}

type rankedFile struct{ index, score int }
type rankedFiles struct {
	items []rankedFile
	keys  []string
}

func (r rankedFiles) better(a, b rankedFile) bool {
	if a.score != b.score {
		return a.score < b.score
	}
	if r.keys[a.index] != r.keys[b.index] {
		return r.keys[a.index] < r.keys[b.index]
	}
	return a.index < b.index // preserve stable ordering of equal keys
}

// A max-heap retains only the best 200 matches, with the worst at the root.
func (r rankedFiles) Len() int           { return len(r.items) }
func (r rankedFiles) Less(i, j int) bool { return r.better(r.items[j], r.items[i]) }
func (r rankedFiles) Swap(i, j int)      { r.items[i], r.items[j] = r.items[j], r.items[i] }
func (r *rankedFiles) Push(v any)        { r.items = append(r.items, v.(rankedFile)) }
func (r *rankedFiles) Pop() any {
	n := len(r.items) - 1
	v := r.items[n]
	r.items = r.items[:n]
	return v
}

func (s *FileSearchState) visible() []projectFile {
	c := &s.ranking
	if len(c.files) != len(s.Files) || (len(s.Files) > 0 && &c.files[0] != &s.Files[0]) {
		c.files = s.Files
		c.keys = make([]string, len(s.Files))
		for i, f := range s.Files {
			c.keys[i] = strings.ToLower(f.relative)
		}
		c.valid = false
	}
	query := s.Filter.String()
	if c.valid && c.query == query {
		return c.visible
	}
	matcher := newFileMatcher(query)
	ranked := &rankedFiles{items: make([]rankedFile, 0, maxVisibleFiles), keys: c.keys}
	for i, key := range c.keys {
		if score, ok := matcher.score(key); ok {
			candidate := rankedFile{index: i, score: score}
			if ranked.Len() < maxVisibleFiles {
				// Fill before heapifying: calling heap.Push for each value
				// would box and allocate every one of the first 200 matches.
				ranked.items = append(ranked.items, candidate)
				if ranked.Len() == maxVisibleFiles {
					heap.Init(ranked)
				}
			} else if ranked.better(candidate, ranked.items[0]) {
				ranked.items[0] = candidate
				heap.Fix(ranked, 0)
			}
		}
	}
	sort.Slice(ranked.items, func(i, j int) bool { return ranked.better(ranked.items[i], ranked.items[j]) })
	out := make([]projectFile, ranked.Len())
	for i, item := range ranked.items {
		out[i] = s.Files[item.index]
	}
	c.query, c.visible, c.valid = query, out, true
	return out
}
