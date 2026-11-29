package pprof

import (
	"fmt"
	"reflect"
	"testing"
)

func TestResolveLocationsPreservesInlineAndMissingSymbols(t *testing.T) {
	p := &Profile{
		Functions: []Function{{ID: 7, Name: "inner"}, {ID: 42, Name: "outer"}, {ID: 7, Name: "duplicate"}},
		Locations: []Location{
			{ID: 90, Lines: []Line{{FunctionID: 7, Line: 2}, {FunctionID: 42, Line: 9}}},
			{ID: 91, Lines: []Line{{FunctionID: 999, Line: 11}}},
			{ID: 92},
			{ID: 90, Lines: []Line{{FunctionID: 42, Line: 99}}},
		},
	}
	index := resolveLocations(p)
	for id, want := range map[uint64][]resolvedLine{
		90: {{Fn: p.Functions[0], Line: 2}, {Fn: p.Functions[1], Line: 9}},
		91: {{Line: 11}},
	} {
		if !reflect.DeepEqual(index[id], want) {
			t.Fatalf("location %d=%+v want %+v", id, index[id], want)
		}
	}
	if len(index[92]) != 0 || len(index[999]) != 0 {
		t.Fatal("invented frames for missing lines/locations")
	}
	// No persistent cache: exported profile fields may change between analyses.
	p.Functions[0].Name = "edited"
	if resolveLocations(p)[90][0].Fn.Name != "edited" {
		t.Fatal("stale symbol cache")
	}
}

func TestBuildTreeWideSiblingsAggregate(t *testing.T) {
	p := &Profile{SampleTypes: []ValueType{{Type: "samples", Unit: "count"}}}
	for i := 1; i <= 100; i++ {
		p.Functions = append(p.Functions, Function{ID: uint64(i), Name: fmt.Sprintf("fn%d", i)})
		p.Locations = append(p.Locations, Location{ID: uint64(i), Lines: []Line{{FunctionID: uint64(i), Line: int64(i)}}})
	}
	for round := 0; round < 3; round++ {
		for i := 1; i <= 100; i++ {
			p.Samples = append(p.Samples, Sample{Locations: []uint64{uint64(i), uint64(i), 0}, Values: []int64{int64(i)}})
		}
	}
	tree := BuildTree(p, "samples")
	if len(tree.Root.Children) != 100 || tree.Total != 15150 {
		t.Fatalf("children=%d total=%d", len(tree.Root.Children), tree.Total)
	}
	for i, child := range tree.Root.Children {
		want := int64(100-i) * 3
		if child.Value != want || child.Self != want || len(child.Children) != 0 {
			t.Fatalf("incorrect aggregation: %+v", child)
		}
	}
}
