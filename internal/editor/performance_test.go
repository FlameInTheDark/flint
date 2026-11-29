package editor

import (
	"fmt"
	"strings"
	"testing"
)

// Model-only costs, excluding highlighting, layout and rasterization.
func BenchmarkBufferEdit(b *testing.B) {
	for _, lines := range []int{1000, 20000} {
		for _, at := range []string{"middle", "end"} {
			b.Run(fmt.Sprintf("%d/%s", lines, at), func(b *testing.B) {
				buf := NewBuffer("", "bench.go", strings.Repeat("\tprintln(123456789)\n", lines))
				pos := buf.TextLen()
				if at == "middle" {
					pos = buf.LineStart(lines / 2)
				}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					buf.SetCursor(pos)
					buf.Insert("x")
					buf.Undo()
				}
			})
		}
	}
}

func BenchmarkBufferNewline(b *testing.B) {
	buf := NewBuffer("", "bench.go", strings.Repeat("\tprintln(123456789)\n", 20000))
	pos := buf.LineStart(10000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.SetCursor(pos)
		buf.Insert("\n")
		buf.Undo()
	}
}
