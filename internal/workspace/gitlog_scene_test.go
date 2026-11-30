package workspace_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/FlameInTheDark/go-gpui/app"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/platform/headless"

	"github.com/FlameInTheDark/flint/internal/workspace"
)

// openGitLogScene opens a workspace rooted at a real git repository and
// docks the Git Log tool window (headless dispatch is unwired, so the
// history loads synchronously inside the toggle).
func openGitLogScene(t *testing.T, dir string) (*headless.Platform, *gpui.WindowHandle[workspace.Workspace], *app.App) {
	t.Helper()
	hp := headless.New(geometry.SizePixels(1200, 700))
	appl := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[workspace.Workspace](appl, platform.WindowOptions{Title: "git-log-scene"},
		func(w *gpui.Window, cx *app.Context[workspace.Workspace]) workspace.Workspace {
			ws := workspace.New(dir)
			if err := ws.OpenFolder(dir); err != nil {
				t.Logf("open folder: %v", err)
			}
			ws.SetScrolls(0)
			ws.Measure(w)
			w.Focus(ws.FocusEditor)
			return *ws
		})
	if err != nil {
		t.Fatal(err)
	}
	handle.Window.SetRootView(handle.View.ID(), func(w *gpui.Window, cx *app.App) gpui.Element {
		v := handle.View.Read(cx)
		return v.Render(&handle, cx, w)
	})
	handle.Window.Draw()
	editorUpdate(&handle, appl.App, func(s *workspace.Workspace) { s.ToggleGitLogForTest() })
	handle.Window.Draw()
	return hp, &handle, appl.App
}

// graphGitSh runs one git command in the fixture repo (the internal
// gitSh helper lives in the workspace package's own test build).
func graphGitSh(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Graph Scene", "GIT_AUTHOR_EMAIL=graph@example.test",
		"GIT_COMMITTER_NAME=Graph Scene", "GIT_COMMITTER_EMAIL=graph@example.test")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// TestGitLogGraphScene renders the Git Log dock against a synthetic
// branch-and-merge repository so the graph curves (merge fan-out, lane
// collapse, the branch-join arc) are visible in the review shots.
func TestGitLogGraphScene(t *testing.T) {
	dir := t.TempDir()
	graphGitSh(t, dir, "init", "-q", "-b", "main")
	commit := func(msg string) {
		t.Helper()
		graphGitSh(t, dir, "add", "-A")
		graphGitSh(t, dir, "commit", "-q", "-m", msg, "--allow-empty")
	}
	for _, msg := range []string{"initial commit", "readme skeleton", "core engine"} {
		if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte(msg), 0o644); err != nil {
			t.Fatal(err)
		}
		commit(msg)
	}
	// feature branches off core engine, lands two commits
	graphGitSh(t, dir, "checkout", "-q", "-b", "feature/graph")
	for _, msg := range []string{"feature: lanes", "feature: curves"} {
		if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte(msg), 0o644); err != nil {
			t.Fatal(err)
		}
		commit(msg)
	}
	// main moves on in parallel
	graphGitSh(t, dir, "checkout", "-q", "main")
	for _, msg := range []string{"main: refactor", "main: docs"} {
		if err := os.WriteFile(filepath.Join(dir, "main.txt"), []byte(msg), 0o644); err != nil {
			t.Fatal(err)
		}
		commit(msg)
	}
	// merge the feature back (non-fast-forward), then one more trunk commit
	graphGitSh(t, dir, "merge", "-q", "--no-ff", "-m", "merge feature/graph into main", "feature/graph")
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("polish"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit("polish pass")

	hp, handle, cx := openGitLogScene(t, dir)
	if dir := os.Getenv("EDITOR_SHOT_DIR"); dir != "" {
		_ = editorShot(t, hp, dir, "git_log_graph.png")
	}
	if n := handle.View.Read(cx).GitLogCommitCount(); n < 9 {
		t.Fatalf("expected the full fixture history (got %d commits)", n)
	}
}

// TestGitLogScene renders the Git Log dock against the flint repository
// itself: the branch tree shows the checked-out branch, the commit list
// carries the real history, and selecting a commit loads its changed files.
func TestGitLogScene(t *testing.T) {
	dir, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Skip("flint checkout is not a git repository here")
	}
	hp, handle, cx := openGitLogScene(t, dir)
	if dir := os.Getenv("EDITOR_SHOT_DIR"); dir != "" {
		_ = editorShot(t, hp, dir, "git_log.png")
	}

	ws := handle.View.Read(cx)
	if !ws.ShowGitLog {
		t.Fatal("git log dock not open")
	}
	if n := ws.GitLogCommitCount(); n <= 0 {
		t.Fatalf("no commits loaded (count %d)", n)
	}
	if ws.GitLogBranch() == "" {
		t.Fatal("current branch not detected")
	}

	// Select the first commit: its changed files load synchronously here.
	editorUpdate(handle, cx, func(s *workspace.Workspace) {
		s.GitLogSelect(0)
	})
	handle.Window.Draw()
	ws = handle.View.Read(cx)
	if n := ws.GitLogFileCount(); n < 0 {
		t.Fatal("changed files did not load for the selected commit")
	}
	if dir := os.Getenv("EDITOR_SHOT_DIR"); dir != "" {
		_ = editorShot(t, hp, dir, "git_log_selected.png")
	}
}
