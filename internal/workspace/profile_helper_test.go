package workspace

import (
	"io"
	"runtime/pprof"
)

// StartFrameProfile begins CPU profiling into w (test-only helper).
func StartFrameProfile(w io.Writer) error {
	return pprof.StartCPUProfile(w)
}

// StopFrameProfile stops the active CPU profile.
func StopFrameProfile() {
	pprof.StopCPUProfile()
}
