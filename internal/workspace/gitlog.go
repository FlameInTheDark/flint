package workspace

// gitlog.go — the Git Log tool window's data layer: commit history with
// graph lanes, the branch/tag tree, the changed files of a commit and the
// commit diff (two git objects against each other). The IntelliJ-style
// three-pane view lives in gitlog_panel.go.

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/FlameInTheDark/flint/internal/editor"
	"github.com/FlameInTheDark/go-gpui/gpui"
)

const (
	gitLogMaxCount = 300
	gitLogOutCap   = 256 << 10
	gitFilesOutCap = 128 << 10
)

// gitLogBranch is one row of the left branch tree.
type gitLogBranch struct {
	name    string // display name: "main", "origin/main", "v1.3.2"
	full    string // ref to pass to git ("refs/heads/main")
	kind    int    // 0 local, 1 remote, 2 tag
	current bool
}

// gitLogEntry is one commit row of the log.
type gitLogEntry struct {
	hash, short string
	parents     []string
	refs        []string // %D decorations: "HEAD -> main", "origin/main", "tag: v1.3.2"
	author      string
	when        string
	subject     string
	lane        int // graph lane this commit's dot sits in
	laneCount   int // lanes in flight at this row (vertical lines to draw)
	colorIdx    int // palette index of the commit's own line
	edges       []gitGraphEdge
	jump        bool // true when the commit opened a fresh lane (filtered history): no incoming line
}

// gitGraphEdge is one connection a row draws across its own height: a
// line enters at column `from` on the row's top edge and leaves at
// column `to` on the bottom edge (same column = the straight vertical
// segments). fromDot marks the merge fan-out: the curve starts at the
// commit dot (mid-row) instead of the top edge.
type gitGraphEdge struct {
	from, to int
	color    int // index into the graph palette (one per branch line)
	fromDot  bool
}

type gitLogData struct {
	repo     string
	branch   string // checked-out branch display name ("" = detached/unborn)
	branches []gitLogBranch
	entries  []gitLogEntry
	ref      string // the ref the log is filtered to ("" = current branch)
	info     string
}

type gitLogLoad struct {
	cancel context.CancelFunc
	data   gitLogData
}

type gitLogFilesLoad struct {
	cancel context.CancelFunc
	hash   string
	files  []toolEntry
}

// gitLoadLog reads the commit history and the branch/tag refs in one shot.
// ref filters the log to a branch ("" = the checked-out HEAD).
func gitLoadLog(ctx context.Context, dir, ref string) gitLogData {
	git, err := exec.LookPath("git")
	if err != nil {
		return gitLogData{info: err.Error()}
	}
	root, err := gitTopLevel(ctx, git, dir)
	if err != nil {
		return gitLogData{info: "Not a Git repository"}
	}
	data := gitLogData{repo: root, ref: ref}

	// Branches and tags: one for-each-ref walk covers local, remote and tags.
	out, err := gitCommand(ctx, git, root, true, "for-each-ref",
		"--format=%(refname)%09%(objectname:short)%09%(upstream:short)%09%(HEAD)",
		"refs/heads", "refs/remotes", "refs/tags").Output()
	if err == nil {
		for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
			parts := strings.Split(line, "\t")
			if len(parts) < 4 || len(parts[0]) == 0 {
				continue
			}
			refname, _, _, headMark := parts[0], parts[1], parts[2], parts[3]
			kind := 0
			name := ""
			switch {
			case strings.HasPrefix(refname, "refs/heads/"):
				name = strings.TrimPrefix(refname, "refs/heads/")
			case strings.HasPrefix(refname, "refs/remotes/"):
				kind = 1
				name = strings.TrimPrefix(refname, "refs/remotes/")
				if strings.HasSuffix(name, "/HEAD") {
					continue
				}
			case strings.HasPrefix(refname, "refs/tags/"):
				kind = 2
				name = strings.TrimPrefix(refname, "refs/tags/")
			default:
				continue
			}
			data.branches = append(data.branches, gitLogBranch{
				name:    name,
				full:    refname,
				kind:    kind,
				current: headMark == "*",
			})
			if headMark == "*" && kind == 0 {
				data.branch = name
			}
		}
	}

	// History: one line per commit, tab separated.
	format := "%H%x09%h%x09%P%x09%an%x09%ad%x09%D%x09%s"
	args := []string{"log", "--max-count=" + fmt.Sprint(gitLogMaxCount), "--date=format:%m/%d/%Y %H:%M", "--no-color", "--pretty=format:" + format}
	if ref != "" {
		args = append(args, ref)
	}
	buf := &boundedGitOutput{limit: gitLogOutCap}
	cmd := gitCommand(ctx, git, root, true, args...)
	cmd.Stdout = buf
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			data.info = "Loading timed out"
		} else if len(buf.bytes) == 0 {
			data.info = "No commits yet"
		}
		return data
	}
	if buf.truncated {
		data.info = fmt.Sprintf("Showing the first %d commits", gitLogMaxCount)
	}
	entries := parseGitLog(string(buf.bytes))
	assignLanes(entries)
	data.entries = entries
	return data
}

// parseGitLog turns the %x09-separated log lines into entries.
func parseGitLog(raw string) []gitLogEntry {
	var entries []gitLogEntry
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 7)
		if len(parts) < 7 {
			continue
		}
		e := gitLogEntry{
			hash:    parts[0],
			short:   parts[1],
			parents: strings.Fields(parts[2]),
			author:  parts[3],
			when:    parts[4],
			subject: parts[6],
		}
		if d := parts[5]; d != "" {
			for _, r := range strings.Split(d, ", ") {
				r = strings.TrimPrefix(r, "tag: ")
				e.refs = append(e.refs, r)
			}
		}
		entries = append(entries, e)
	}
	return entries
}

// assignLanes computes the graph geometry of every commit row: the lane
// of the dot, the lanes in flight, and the edges that connect this row's
// top edge to its bottom edge (or to the dot). Lanes track branch tips in
// flight; a commit takes its slot, the first parent inherits it in place
// (straight line) and further parents open new lanes (merge fan-out).
// Every hash keeps the palette index it was first given, so a branch line
// keeps one color from its branch point to its merge — and the first
// parent inheriting a slot passes the line's color on, the IntelliJ look.
func assignLanes(entries []gitLogEntry) {
	var lanes []string
	colors := make(map[string]int, len(entries))
	nextColor := 0
	colorOf := func(h string) int {
		c, ok := colors[h]
		if !ok {
			c = nextColor % gitLogPaletteSize
			colors[h] = c
			nextColor++
		}
		return c
	}
	indexOf := func(list []string, h string) int {
		for j, v := range list {
			if v == h {
				return j
			}
		}
		return -1
	}
	for i := range entries {
		e := &entries[i]
		top := append([]string(nil), lanes...)
		lane := indexOf(top, e.hash)
		if lane < 0 {
			// The log jumped (filtered to a ref): the commit opens a fresh
			// lane — no incoming line above the dot.
			lane = len(top)
			e.jump = i > 0
		}
		e.lane = lane
		e.colorIdx = colorOf(e.hash)

		// Advance: the commit is consumed, its parents continue the lines.
		// bottom = waiting lanes after this row.
		bottom := append([]string{}, top...)
		if lane < len(bottom) {
			bottom = append(bottom[:lane], bottom[lane+1:]...)
		}
		firstParentPlaced := false
		for k, p := range e.parents {
			if p == "" || indexOf(bottom, p) >= 0 {
				continue
			}
			if k == 0 && !firstParentPlaced {
				// First parent inherits the slot: the through-line.
				bottom = append(bottom, "")
				copy(bottom[lane+1:], bottom[lane:])
				bottom[lane] = p
				firstParentPlaced = true
			} else {
				bottom = append(bottom, p)
			}
		}

		// Continuing lanes: every waiting hash keeps flowing, shifting left
		// when the consumed slot collapsed the column (the lane-collapse
		// curve IntelliJ draws).
		for j, h := range top {
			if h == e.hash {
				continue
			}
			if j2 := indexOf(bottom, h); j2 >= 0 {
				e.edges = append(e.edges, gitGraphEdge{from: j, to: j2, color: colorOf(h)})
			}
		}
		// The commit's own line runs through the dot into the slot the
		// first parent inherited (one straight segment; the dot paints
		// over its middle). The through-line keeps the commit's color.
		if firstParentPlaced {
			colors[e.parents[0]] = e.colorIdx
			e.edges = append(e.edges, gitGraphEdge{from: lane, to: lane, color: e.colorIdx})
		} else if len(e.parents) > 0 {
			// The first parent is already waiting in another lane: the
			// commit's line curves onto it — the branch-join arc.
			if j2 := indexOf(bottom, e.parents[0]); j2 >= 0 {
				e.edges = append(e.edges, gitGraphEdge{from: lane, to: j2, color: e.colorIdx, fromDot: true})
			}
		}
		// Merge fan-out: every parent that opened a new lane gets a curve
		// from the dot out to that lane, colored by its own line.
		for k, p := range e.parents {
			if p == "" || (k == 0 && firstParentPlaced) {
				continue
			}
			if indexOf(top, p) >= 0 {
				continue // already waiting: its lane just passes through
			}
			if j2 := indexOf(bottom, p); j2 >= 0 {
				e.edges = append(e.edges, gitGraphEdge{from: lane, to: j2, color: colorOf(p), fromDot: true})
			}
		}

		if len(bottom) > len(top) {
			e.laneCount = len(bottom)
		} else {
			e.laneCount = len(top)
		}
		if lane >= e.laneCount {
			e.laneCount = lane + 1
		}
		lanes = bottom
	}
}

// gitCommitFiles lists the paths a commit touches (status letter per file).
func gitCommitFiles(ctx context.Context, dir, hash string) []toolEntry {
	git, err := exec.LookPath("git")
	if err != nil {
		return nil
	}
	buf := &boundedGitOutput{limit: gitFilesOutCap}
	cmd := gitCommand(ctx, git, dir, true, "diff-tree", "--no-commit-id", "-r", "--root",
		"--name-status", "--no-renames", hash)
	cmd.Stdout = buf
	if err := cmd.Run(); err != nil {
		return nil
	}
	var files []toolEntry
	for _, line := range strings.Split(string(buf.bytes), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		letter, path, found := strings.Cut(line, "\t")
		if !found || letter == "" {
			continue
		}
		files = append(files, toolEntry{
			label: path,
			badge: letter[:1],
		})
	}
	return files
}

// loadCommitDiff diffs one path between a commit and its first parent —
// both sides come straight from git objects (no working tree involved).
func loadCommitDiff(ctx context.Context, root, hash, parent, path string) diffResult {
	git, err := exec.LookPath("git")
	if err != nil {
		return diffResult{note: err.Error()}
	}
	object := func(rev string) ([]byte, error) {
		buf := &boundedGitOutput{limit: diffLimit}
		cmd := gitCommand(ctx, git, root, true, "cat-file", "blob", rev+":"+filepath.ToSlash(path))
		cmd.Stdout = buf
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("cannot read %s:%s: %w", rev, path, err)
		}
		if buf.truncated {
			return nil, fmt.Errorf("file is too large for the diff viewer")
		}
		return buf.bytes, nil
	}
	var left, right []byte
	if parent != "" {
		left, _ = object(parent) // missing on the parent side = added here
	}
	right, err = object(hash)
	if err != nil {
		return diffResult{note: err.Error()}
	}
	for _, b := range [][]byte{left, right} {
		if len(b) == 0 {
			continue
		}
		if strings.IndexByte(string(b), 0) >= 0 {
			return diffResult{note: "Binary file · a text diff is not available"}
		}
	}
	if string(left) == string(right) {
		return diffResult{note: "No text differences"}
	}
	a, b := diffLines(left), diffLines(right)
	if len(a) > 12000 || len(b) > 12000 {
		return diffResult{note: "Too many lines for the diff viewer"}
	}
	return diffResult{rows: alignDiff(a, b)}
}

// startGitLogLoad refreshes the log (off the UI thread, like startToolLoad).
func (ws *Workspace) startGitLogLoad(update updateFn, w *gpui.Window) {
	if old := ws.tools.gitLog; old != nil {
		old.cancel()
	}
	dir := ws.Root
	if dir == "" {
		if b := ws.Buf(); b != nil && b.Path != "" {
			dir = filepath.Dir(b.Path)
		}
	}
	ref := ws.tools.gitLogRef
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	load := &gitLogLoad{cancel: cancel, data: gitLogData{info: "Loading history…", ref: ref}}
	ws.tools.gitLog = load
	if dispatch := ws.dispatch; dispatch != nil && update != nil && w != nil {
		go func() {
			data := gitLoadLog(ctx, dir, ref)
			cancel()
			defer func() { _ = recover() }()
			dispatch(func() {
				defer func() { _ = recover() }()
				update(func(s *Workspace) {
					if s.tools.gitLog == load {
						load.data = data
						s.tools.gitLogSel = 0
						s.tools.gitLogFiles = nil
					}
				})
				w.Refresh()
			})
		}()
	} else {
		load.data = gitLoadLog(ctx, dir, ref)
		cancel()
	}
}

// startGitLogFiles loads the changed files of the selected commit.
func (ws *Workspace) startGitLogFiles(hash string, update updateFn, w *gpui.Window) {
	if old := ws.tools.gitLogFiles; old != nil {
		old.cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	load := &gitLogFilesLoad{cancel: cancel, hash: hash}
	ws.tools.gitLogFiles = load
	if dispatch := ws.dispatch; dispatch != nil && update != nil && w != nil {
		go func() {
			files := gitCommitFiles(ctx, ws.tools.gitLog.data.repo, hash)
			cancel()
			defer func() { _ = recover() }()
			dispatch(func() {
				defer func() { _ = recover() }()
				update(func(s *Workspace) {
					if s.tools.gitLogFiles == load {
						load.files = files
					}
				})
				w.Refresh()
			})
		}()
	} else {
		load.files = gitCommitFiles(ctx, ws.tools.gitLog.data.repo, hash)
		cancel()
	}
}

// startGitLogAction runs a mutating git op for the log view (checkout,
// pull) with the git panel's message surface and refreshes both panels.
func (ws *Workspace) startGitLogAction(root, action, value string, update updateFn, w *gpui.Window) {
	if ws.tools.gitOp != nil {
		ws.tools.gitMessage, ws.tools.gitMessageError = "a Git action is already running", true
		w.Refresh()
		return
	}
	timeout := 30 * time.Second
	if action == "pull" {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	op := &gitOperation{cancel: cancel}
	ws.tools.gitOp = op
	ws.tools.gitMessage = ""
	if dispatch := ws.dispatch; dispatch != nil {
		go func() {
			err := runGitChange(ctx, root, action, value)
			cancel()
			defer func() { _ = recover() }()
			dispatch(func() {
				defer func() { _ = recover() }()
				update(func(s *Workspace) {
					if s.tools.gitOp != op {
						return
					}
					s.tools.gitOp = nil
					s.tools.gitMessageError = err != nil
					switch {
					case err != nil:
						s.tools.gitMessage = err.Error()
					case action == "checkout":
						s.tools.gitMessage = "Branch checked out"
						s.tools.gitLogRef = ""
					case action == "pull":
						s.tools.gitMessage = "Pull complete"
					}
					s.markTreeGitDirty()
					s.startGitLogLoad(update, w)
					if s.tools.git != nil {
						s.startToolLoad("git", update, w)
					}
				})
				w.Refresh()
			})
		}()
	} else {
		err := runGitChange(ctx, root, action, value)
		cancel()
		ws.tools.gitOp = nil
		ws.tools.gitMessageError = err != nil
		_ = err
	}
}

// openGitCommitDiff opens the commit's diff of one path in a diff tab
// (both sides from git objects — the working tree is never touched).
func (ws *Workspace) openGitCommitDiff(root, hash, short, parent, path string, update updateFn, w *gpui.Window) {
	var buf *editor.Buffer
	for i, b := range ws.Buffers {
		if d := ws.diffs[b]; d != nil && d.root == root && d.commit == hash && d.entry.label == path {
			d.cancel()
			ws.Active, buf = i, b
			break
		}
	}
	if buf == nil {
		buf = editor.NewBuffer("", "Diff: "+filepath.Base(path)+" @ "+short, "")
		buf.Kind = editor.KindDiff
		ws.addBuffer(buf)
	}
	if ws.diffs == nil {
		ws.diffs = make(map[*editor.Buffer]*diffTab)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	tab := &diffTab{root: root, commit: hash, parent: parent,
		entry: toolEntry{label: path}, result: diffResult{note: "Loading diff…"}, cancel: cancel}
	ws.diffs[buf] = tab
	if dispatch := ws.dispatch; dispatch != nil {
		go func() {
			result := loadCommitDiff(ctx, root, hash, parent, path)
			cancel()
			defer func() { _ = recover() }()
			dispatch(func() {
				defer func() { _ = recover() }()
				update(func(s *Workspace) {
					if s.diffs[buf] == tab {
						tab.setResult(result)
					}
				})
				w.Refresh()
			})
		}()
	} else {
		tab.setResult(loadCommitDiff(ctx, root, hash, parent, path))
		cancel()
	}
}

// GitLogCommitCount reports the loaded history size (-1 = not loaded);
// the headless scenes and tests introspect the dock through it.
func (ws *Workspace) GitLogCommitCount() int {
	if ws.tools.gitLog == nil {
		return -1
	}
	return len(ws.tools.gitLog.data.entries)
}

// GitLogBranch reports the checked-out branch the log shows.
func (ws *Workspace) GitLogBranch() string {
	if ws.tools.gitLog == nil {
		return ""
	}
	return ws.tools.gitLog.data.branch
}

// GitLogFileCount reports the changed files loaded for the selected commit.
func (ws *Workspace) GitLogFileCount() int {
	if ws.tools.gitLogFiles == nil {
		return -1
	}
	return len(ws.tools.gitLogFiles.files)
}

// GitLogSelect selects a commit row and loads its changed files
// (test/scene introspection helper).
func (ws *Workspace) GitLogSelect(idx int) {
	ws.tools.gitLogSel = idx
	ws.tools.gitLogFileSel = 0
	if ws.tools.gitLog != nil && idx >= 0 && idx < len(ws.tools.gitLog.data.entries) {
		ws.startGitLogFiles(ws.tools.gitLog.data.entries[idx].hash, nil, nil)
	}
}

// ToggleGitLogForTest opens/closes the dock from external test packages
// (the headless scenes; the dispatch is unwired, the load runs inline).
func (ws *Workspace) ToggleGitLogForTest() { ws.toggleGitLog(nil, nil) }
