package editor

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func assertBufferIndexes(t *testing.T, b *Buffer, want string) {
	t.Helper()
	if b.Text() != want || b.TextLen() != len(want) {
		t.Fatalf("text=%q length=%d; want %q (%d)", b.Text(), b.TextLen(), want, len(want))
	}
	lines := strings.Split(want, "\n")
	if !slices.Equal(b.Lines, lines) || len(b.lineCols) != len(lines) || len(b.lineStarts) != len(lines) {
		t.Fatal("line tables out of sync")
	}
	off, widest := 0, 0
	for i, line := range lines {
		cols := DisplayCols(line)
		if b.LineStart(i) != off || b.LineCols(i) != cols {
			t.Fatalf("line %d: offset=%d width=%d; want %d, %d", i, b.LineStart(i), b.LineCols(i), off, cols)
		}
		widest = max(widest, cols)
		for col := range line {
			li, lc := b.OffsetToLC(off + col)
			if li != i || lc != col || b.LCToOffset(i, col) != off+col {
				t.Fatalf("offset mapping failed at %d:%d", i, col)
			}
		}
		off += len(line) + 1
	}
	if b.MaxLineCols() != widest {
		t.Fatalf("max width=%d; want %d", b.MaxLineCols(), widest)
	}
}

// Cross-check splices, widths, offsets and undo/redo against a plain string
// model, including multi-line replacement and UTF-8/tab geometry.
func TestBufferRandomEditsKeepIndexes(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	original := "package main\n\tprintln(\"界\")\n\n"
	b := NewBuffer("", "test.go", original)
	want := original
	snapshots := []string{original}
	for i := 0; i < 400; i++ {
		boundaries := []int{0}
		for off := 0; off < len(want); {
			_, size := utf8.DecodeRuneInString(want[off:])
			off += size
			boundaries = append(boundaries, off)
		}
		s, e := boundaries[rng.Intn(len(boundaries))], boundaries[rng.Intn(len(boundaries))]
		if s > e {
			s, e = e, s
		}
		text := []string{"", "x", "\t界", "\n", "abc\n\tdef\n", "é"}[rng.Intn(6)]
		b.SetCursor(s)
		b.ExtendCursor(e)
		b.Insert(text)
		want = want[:s] + text + want[e:]
		snapshots = append(snapshots, want)
		assertBufferIndexes(t, b, want)
		if b.Dirty != (want != original) {
			t.Fatal("dirty state differs from saved content")
		}
	}
	for i := len(snapshots) - 2; i >= 0; i-- {
		if !b.Undo() {
			t.Fatal("missing undo")
		}
		assertBufferIndexes(t, b, snapshots[i])
	}
	if b.Dirty {
		t.Fatal("undoing all edits must restore clean state")
	}
	for i := 1; i < len(snapshots); i++ {
		if !b.Redo() {
			t.Fatal("missing redo")
		}
		assertBufferIndexes(t, b, snapshots[i])
	}
}

func TestBufferEditReusesLineTables(t *testing.T) {
	b := NewBuffer("", "test.go", strings.Repeat("long line here\n", 20000))
	lines, cols, starts := &b.Lines[0], &b.lineCols[0], &b.lineStarts[0]
	b.SetCursor(b.LineStart(10000))
	b.Insert("x")
	if lines != &b.Lines[0] || cols != &b.lineCols[0] || starts != &b.lineStarts[0] {
		t.Fatal("single-line typing allocated document-sized line tables")
	}
}

func TestTabSizeInvalidatesBufferGeometry(t *testing.T) {
	old := TabSize()
	t.Cleanup(func() { SetTabSize(old) })
	SetTabSize(4)
	b := NewBuffer("", "test.go", "\tx\n\t\ty")
	if b.MaxLineCols() != 9 {
		t.Fatal("bad initial width")
	}
	SetTabSize(8)
	if b.LineCols(0) != 9 || b.MaxLineCols() != 17 {
		t.Fatal("stale widths after settings change")
	}
	b.SetCursor(0)
	b.Insert("a")
	assertBufferIndexes(t, b, "a\tx\n\t\ty")
	SetTabSize(2)
	b.Undo()
	assertBufferIndexes(t, b, "\tx\n\t\ty")
}

func TestUndoRedoReleasePoppedSlots(t *testing.T) {
	b := NewBuffer("", "test.txt", "")
	b.Insert("first")
	b.Insert("second")
	undoSlots := b.undo[:len(b.undo)]
	b.Undo()
	if undoSlots[len(undoSlots)-1] != (Op{}) {
		t.Fatal("popped undo slot retains edit text")
	}
	redoSlots := b.redo[:len(b.redo)]
	b.Redo()
	if redoSlots[len(redoSlots)-1] != (Op{}) {
		t.Fatal("popped redo slot retains edit text")
	}
}
