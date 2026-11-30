package workspace

import (
	"testing"
)

// TestAssignLanesMergeFanOut walks a small branch-and-merge history and
// checks the lane geometry: the merge fans out a curve to the feature
// lane, the feature line runs straight while it is the newest commit, and
// the join curve lands on the parent's lane.
func TestAssignLanesMergeFanOut(t *testing.T) {
	// Log order (newest first), parents by hash:
	//   m  <- [d, f2]   the merge
	//   f2 <- [f1]      feature tip
	//   d  <- [c]       main work after the branch point
	//   f1 <- [c]       feature base (c is shared)
	//   c  <- [b]
	//   b  <- [a]
	//   a
	entries := []gitLogEntry{
		{hash: "m", parents: []string{"d", "f2"}},
		{hash: "f2", parents: []string{"f1"}},
		{hash: "d", parents: []string{"c"}},
		{hash: "f1", parents: []string{"c"}},
		{hash: "c", parents: []string{"b"}},
		{hash: "b", parents: []string{"a"}},
		{hash: "a"},
	}
	assignLanes(entries)

	get := func(hash string) *gitLogEntry {
		for i := range entries {
			if entries[i].hash == hash {
				return &entries[i]
			}
		}
		t.Fatalf("entry %q missing", hash)
		return nil
	}

	// The merge sits in lane 0 and opens the feature lane: one fan-out
	// curve from the dot to lane 1 plus its own through-line.
	m := get("m")
	if m.lane != 0 || m.laneCount != 2 {
		t.Fatalf("merge lane=%d count=%d, want 0/2", m.lane, m.laneCount)
	}
	var fanout *gitGraphEdge
	for i := range m.edges {
		if m.edges[i].fromDot {
			e := m.edges[i]
			fanout = &m.edges[i]
			if e.from != 0 || e.to != 1 {
				t.Fatalf("merge fan-out %v->%v, want 0->1", e.from, e.to)
			}
		}
	}
	if fanout == nil {
		t.Fatal("merge has no fan-out edge")
	}
	if !m.hasThroughEdge(0) {
		t.Fatal("merge has no through-line at lane 0")
	}

	// The feature tip rides lane 1 and its line continues into f1's slot.
	f2 := get("f2")
	if f2.lane != 1 {
		t.Fatalf("f2 lane=%d, want 1", f2.lane)
	}
	if !f2.hasThroughEdge(1) {
		t.Fatalf("f2 missing through-line at lane 1 (edges %v)", f2.edges)
	}
	// Line colors: f2 opened its line at the merge (fan-out color), and the
	// through-line keeps that color into f1.
	if f2.edges[throughEdgeOf(f2)].color != fanout.color {
		t.Fatalf("feature line color changed across the tip: fan-out %d, through %d", fanout.color, f2.edges[throughEdgeOf(f2)].color)
	}

	// f1 is a shared-ancestor leaf: its line curves onto c's lane below.
	f1 := get("f1")
	if f1.lane != 1 {
		t.Fatalf("f1 lane=%d, want 1", f1.lane)
	}
	var join *gitGraphEdge
	for i := range f1.edges {
		if f1.edges[i].fromDot {
			e := f1.edges[i]
			join = &f1.edges[i]
			if e.to != 0 {
				t.Fatalf("f1 join lands on lane %d, want 0", e.to)
			}
		}
	}
	if join == nil {
		t.Fatal("f1 has no join curve onto the parent lane")
	}

	// The main line never leaves lane 0.
	for _, h := range []string{"d", "c", "b", "a"} {
		if e := get(h); e.lane != 0 {
			t.Fatalf("%s lane=%d, want 0", h, e.lane)
		}
	}
	// After the merge the graph collapses back to one lane at the trunk.
	if a := get("a"); a.laneCount != 1 {
		t.Fatalf("root laneCount=%d, want 1", a.laneCount)
	}
}

// TestAssignLanesColorStability pins the IntelliJ color rule: a line keeps
// one palette index for its whole run, the through-line passes the color
// from a commit to the parent that inherits its slot, and the two lines
// meeting at the merge stay distinguishable.
func TestAssignLanesColorStability(t *testing.T) {
	entries := []gitLogEntry{
		{hash: "m", parents: []string{"d", "f2"}},
		{hash: "f2", parents: []string{"f1"}},
		{hash: "f1", parents: []string{"c"}},
		{hash: "d", parents: []string{"c"}},
		{hash: "c", parents: []string{"b"}},
		{hash: "b"},
	}
	assignLanes(entries)
	get := func(hash string) *gitLogEntry {
		for i := range entries {
			if entries[i].hash == hash {
				return &entries[i]
			}
		}
		t.Fatalf("entry %q missing", hash)
		return nil
	}
	// The merge and its first parent share the through-line color.
	if get("m").colorIdx != get("d").colorIdx {
		t.Fatalf("merge color %d differs from its trunk parent %d", get("m").colorIdx, get("d").colorIdx)
	}
	// The feature line keeps one color across the tip pair.
	if get("f1").colorIdx != get("f2").colorIdx {
		t.Fatalf("feature line color drifted: f1=%d f2=%d", get("f1").colorIdx, get("f2").colorIdx)
	}
	// Below the branch point the shared ancestor line continues through c
	// and b in one color (the child that carried it first passed it on).
	if get("c").colorIdx != get("b").colorIdx {
		t.Fatalf("c color %d differs from b %d", get("c").colorIdx, get("b").colorIdx)
	}
	// The two lines meeting at the merge are distinguishable.
	if get("d").colorIdx == get("f2").colorIdx {
		t.Fatal("merge trunk and feature lines share one color")
	}
}

func (e *gitLogEntry) hasThroughEdge(lane int) bool {
	for _, ed := range e.edges {
		if ed.from == lane && ed.to == lane && !ed.fromDot {
			return true
		}
	}
	return false
}

func throughEdgeOf(e *gitLogEntry) int {
	for i, ed := range e.edges {
		if ed.from == e.lane && ed.to == e.lane && !ed.fromDot {
			return i
		}
	}
	return 0
}
