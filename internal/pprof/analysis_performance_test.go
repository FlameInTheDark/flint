package pprof

import (
	"fmt"
	"testing"
)

func benchmarkProfile() *Profile {
	p := &Profile{SampleTypes: []ValueType{{Type: "cpu", Unit: "nanoseconds"}}}
	for i := 1; i <= 3000; i++ {
		p.Functions = append(p.Functions, Function{ID: uint64(i), Name: fmt.Sprintf("pkg.fn%d", i), Filename: "bench.go"})
		p.Locations = append(p.Locations, Location{ID: uint64(i), Lines: []Line{{FunctionID: uint64(i), Line: int64(i)}}})
	}
	for i := 0; i < 1000; i++ {
		s := Sample{Values: []int64{10}}
		for j := 0; j < 12; j++ {
			s.Locations = append(s.Locations, uint64((i*13+j*71)%3000+1))
		}
		p.Samples = append(p.Samples, s)
	}
	return p
}

func BenchmarkProfileAnalysis(b *testing.B) {
	p := benchmarkProfile()
	for _, op := range []string{"tree", "top", "source"} {
		b.Run(op, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				switch op {
				case "tree":
					BuildTree(p, "cpu")
				case "top":
					Top(p, "cpu", "cum")
				case "source":
					AnnotateLines(p, "bench.go", "pkg.fn10", "cpu")
				}
			}
		})
	}
}
