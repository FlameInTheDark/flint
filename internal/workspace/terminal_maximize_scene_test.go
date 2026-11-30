package workspace_test

import (
	"os"
	"testing"

	"github.com/FlameInTheDark/flint/internal/workspace"
)

// TestTerminalMaximizeScene drives the terminal dock's tool-window
// maximize: the dock takes the whole editor area (the editor pane and the
// other docks hide) and the stored height survives the restore.
func TestTerminalMaximizeScene(t *testing.T) {
	hp, handle, cx := openEditorWindowWith(t, editorWideContent())
	_ = hp

	editorUpdate(handle, cx, func(s *workspace.Workspace) {
		s.ToggleTerminal(nil)
		s.ToggleTermMaximize()
	})
	handle.Window.Draw()

	ws := handle.View.Read(cx)
	if !ws.ShowTerminal || !ws.IsTermMaximized() {
		t.Fatal("terminal not maximized")
	}
	if dir := os.Getenv("EDITOR_SHOT_DIR"); dir != "" {
		_ = editorShot(t, hp, dir, "terminal_maximized.png")
	}

	// Restore brings the editor back.
	editorUpdate(handle, cx, func(s *workspace.Workspace) {
		s.ToggleTermMaximize()
	})
	handle.Window.Draw()
	if ws := handle.View.Read(cx); ws.IsTermMaximized() {
		t.Fatal("maximize did not restore")
	}
}
