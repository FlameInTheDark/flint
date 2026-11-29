package editor

import "slices"

// ensureLineCols invalidates geometry on settings changes, not just edits.
// Inactive buffers refresh lazily when next displayed.
func (b *Buffer) ensureLineCols() {
	if b.colsTabSize == TabSize() {
		return
	}
	b.maxCols = 0
	for i, line := range b.Lines {
		b.lineCols[i] = DisplayCols(line)
		b.maxCols = max(b.maxCols, b.lineCols[i])
	}
	b.colsTabSize = TabSize()
}

// spliceLines updates all three parallel line tables. slices.Replace reuses
// capacity and clears removed string references so deleted text can be collected.
// Widths of unchanged lines never need re-measuring, even when the widest line
// shrinks: finding the new maximum only scans the cached integer widths.
func (b *Buffer) spliceLines(start, end int, lines []string) {
	b.ensureLineCols()
	rescanMax := false
	for _, cols := range b.lineCols[start:end] {
		rescanMax = rescanMax || cols == b.maxCols
	}
	oldEnd := b.total + 1
	if end < len(b.Lines) {
		oldEnd = b.lineStarts[end]
	}
	off := b.lineStarts[start]
	b.Lines = slices.Replace(b.Lines, start, end, lines...)
	// Only the inserted span needs fresh widths and offsets. Replacing with
	// zeroes first allows both indexes to grow together without aliasing.
	widths := make([]int, len(lines))
	for i, line := range lines {
		widths[i] = DisplayCols(line)
	}
	b.lineCols = slices.Replace(b.lineCols, start, end, widths...)
	b.lineStarts = slices.Replace(b.lineStarts, start, end, widths...)
	for i, line := range lines {
		b.lineStarts[start+i] = off
		off += len(line) + 1
		b.maxCols = max(b.maxCols, widths[i])
	}
	delta := off - oldEnd
	for i := start + len(lines); i < len(b.lineStarts); i++ {
		b.lineStarts[i] += delta
	}
	b.total += delta
	if rescanMax {
		b.maxCols = slices.Max(b.lineCols)
	}
}
