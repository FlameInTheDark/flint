package pprof

// resolveLocations builds a per-analysis symbol index in O(functions + inline
// frames). Previously each sample frame linearly searched both symbol tables,
// making analysis scale with samples * depth * (locations + functions).
// Keeping the index local avoids stale data or locks on exported Profile slices.
func resolveLocations(p *Profile) map[uint64][]resolvedLine {
	functions := make(map[uint64]Function, len(p.Functions))
	for _, fn := range p.Functions {
		if _, exists := functions[fn.ID]; !exists {
			functions[fn.ID] = fn
		}
	}
	n := 0
	for _, loc := range p.Locations {
		n += len(loc.Lines)
	}
	frames := make([]resolvedLine, 0, n)
	locations := make(map[uint64][]resolvedLine, len(p.Locations))
	for _, loc := range p.Locations {
		if _, exists := locations[loc.ID]; exists {
			continue // preserve first-ID-wins behavior for malformed duplicates
		}
		start := len(frames)
		for _, line := range loc.Lines {
			frames = append(frames, resolvedLine{Fn: functions[line.FunctionID], Line: line.Line})
		}
		locations[loc.ID] = frames[start:len(frames):len(frames)]
	}
	return locations
}
