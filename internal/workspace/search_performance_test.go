package workspace

import (
	"fmt"
	"testing"
)

func benchmarkSearchState() *FileSearchState {
	s := &FileSearchState{}
	for i := 0; i < maxProjectFiles; i++ {
		s.Files = append(s.Files, projectFile{path: fmt.Sprintf("/project/pkg%d/main%d.go", i%100, i), relative: fmt.Sprintf("pkg%d/main%d.go", i%100, i)})
	}
	s.Filter.Set("main")
	return s
}

func BenchmarkFileSearchVisible(b *testing.B) {
	s := benchmarkSearchState()
	s.visible()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.visible()
	}
}

func BenchmarkFileSearchQuery(b *testing.B) {
	s := benchmarkSearchState()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.Filter.Set(fmt.Sprintf("main%d", i%10))
		s.visible()
	}
}
