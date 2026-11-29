package editor

import (
	"reflect"
	"testing"
)

func BenchmarkFindMatchesOnLine(b *testing.B) {
	f := &FindState{}
	for i := 0; i < 100000; i++ {
		f.Matches = append(f.Matches, [2]int{i * 10, i*10 + 3})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.MatchesOnLine(500000, 500090)
	}
}

func TestFindMatchesUnicodeByteOffsets(t *testing.T) {
	for _, tc := range []struct {
		text, query string
		want        [][2]int
	}{
		{"İ before NEEDLE", "needle", [][2]int{{10, 16}}},
		{"İ Ⱥ NEEDLE", "needle", [][2]int{{6, 12}}},
		{"Kelvin kelvin", "kelvin", [][2]int{{0, 8}, {9, 15}}},
		{"héLLo héllo", "HÉLLO", [][2]int{{0, 6}, {7, 13}}},
		{"a[b] A[B]", "[b]", [][2]int{{1, 4}, {6, 9}}},
		{"anything", "", nil},
	} {
		if got := FindMatches(tc.text, tc.query); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("FindMatches(%q, %q)=%v want %v", tc.text, tc.query, got, tc.want)
		}
	}
}

func TestFindMatchesOnLineBounds(t *testing.T) {
	f := &FindState{Matches: [][2]int{{0, 3}, {5, 10}, {12, 15}, {20, 30}}}
	for _, tc := range []struct {
		start, end int
		want       [][2]int
	}{
		{3, 5, nil}, {3, 3, nil}, {30, 40, nil}, {0, 3, f.Matches[:1]},
		{8, 13, f.Matches[1:3]}, {16, 25, f.Matches[3:]},
	} {
		got := f.MatchesOnLine(tc.start, tc.end)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("range %d:%d=%v want %v", tc.start, tc.end, got, tc.want)
		}
	}
}
