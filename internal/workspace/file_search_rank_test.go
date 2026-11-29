package workspace

import (
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// Compare the bounded heap to the original stable full-sort ranking.
func TestFileSearchBoundedRankingMatchesFullSort(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	s := &FileSearchState{}
	for i := 0; i < 3000; i++ {
		rel := fmt.Sprintf("pkg%d/File%d.go", rng.Intn(40), rng.Intn(100))
		if i%7 == 0 {
			rel = strings.ToUpper(rel)
		}
		if i%11 == 0 {
			rel = "界/é/" + rel
		}
		s.Files = append(s.Files, projectFile{path: fmt.Sprint(i), relative: rel})
	}
	for _, query := range []string{"", "file", "File1", "pfg", "GO", "界", "é", "  file9 ", "no matches"} {
		s.Filter.Set(query)
		type scored struct {
			file  projectFile
			score int
		}
		all := []scored{}
		for _, f := range s.Files {
			if score, ok := fileSearchScore(f.relative, query); ok {
				all = append(all, scored{f, score})
			}
		}
		sort.SliceStable(all, func(i, j int) bool {
			if all[i].score != all[j].score {
				return all[i].score < all[j].score
			}
			return strings.ToLower(all[i].file.relative) < strings.ToLower(all[j].file.relative)
		})
		all = all[:min(len(all), maxVisibleFiles)]
		want := make([]projectFile, len(all))
		for i, item := range all {
			want[i] = item.file
		}
		got := s.visible()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ranking differs for query %q", query)
		}
		cached := s.visible()
		if len(got) > 0 && &got[0] != &cached[0] {
			t.Fatal("unchanged frame rebuilt results")
		}
	}
}

func TestFileSearchRankingInvalidation(t *testing.T) {
	s := &FileSearchState{}
	if len(s.visible()) != 0 {
		t.Fatal("empty index has results")
	}
	s.Files = []projectFile{{relative: "a.go"}, {relative: "b.go"}}
	if s.visible()[0].relative != "a.go" {
		t.Fatal("index completion did not invalidate cache")
	}
	s.Files = []projectFile{{relative: "z.go"}, {relative: "c.go"}}
	if s.visible()[0].relative != "c.go" {
		t.Fatal("same-length index replacement did not invalidate cache")
	}
	s.Filter.Set("z")
	if got := s.visible(); len(got) != 1 || got[0].relative != "z.go" {
		t.Fatal("query did not invalidate cache")
	}
	s.Files = nil
	if len(s.visible()) != 0 {
		t.Fatal("cleared index has stale results")
	}
}
