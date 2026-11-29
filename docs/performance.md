# Performance and refactoring review

Date: 2026-11-29. Baseline: `4c199bbfdd3513650f724d294ffcdcb04f594a29`.

## Scope and approach

Flint is a native desktop application, not a browser application. The review
covers the editor model/rendering, file loading, project search/tree, Git,
Markdown, terminal, language-server/task/debug integration, and profiler. It
combines source inspection, existing interaction/geometry tests, model
benchmarks, software-rendered frame benchmarks, and CPU profiling. This is not
a proof that every possible workload or platform is problem-free.

The application already has important optimizations worth preserving: visible
editor/tree/terminal rows are virtualized, highlight/minimap and profiler layouts
are cached, pointer events are coalesced, and most external-tool work runs away
from the UI thread with cancellation or stale-result checks. Replacing these
systems wholesale would add risk without evidence of a benefit.

## Implemented improvements

| Problem | Change | Coverage |
| --- | --- | --- |
| Every edit allocated line/width/offset tables proportional to document size; editing a widest line re-measured unchanged text | Splice parallel line tables in place, shift only trailing offsets, reuse cached widths when finding a new maximum | Deterministic randomized UTF-8/multiline edits against a string model, full undo/redo replay, table identity checks, edit benchmarks |
| Tab-size changes left inactive buffer widths and minimap geometry stale | Lazy width invalidation keyed by tab size; tab size is also part of the minimap cache key | Width/offset checks across settings changes, editing, and undo; existing settings/visual tests |
| Ctrl+P rescanned and sorted up to 20,000 files on every redraw | Separate ranking from UI/lifecycle code; cache normalized paths and results for an immutable file snapshot/query; retain only the best 200 candidates in a bounded heap | Compare with a stable full-sort oracle, duplicate/case/Unicode keys, empty results, query/index replacement invalidation, interaction tests |
| Find highlighting scanned all document matches and allocated a new slice for each visible line | Binary-search the sorted, non-overlapping match ranges; return a read-only slice of intersecting results | Boundary/multiline intersection tests and a 100,000-match benchmark |
| Unicode lowercasing could change byte lengths and move find highlights/carets | Preserve the ASCII string fast path; use literal Unicode regex folding with original byte offsets for non-ASCII input | Byte-offset regressions including `İ`, `Ⱥ`, `K`, accented text, and literal punctuation |
| Binary files were read in full, then sliced to 16 MiB, retaining the full allocation | Probe the first 8 KiB, then bound binary reads to 16 MiB plus one truncation-detection byte; bound encoded image reads before decoding | Sparse 1 GiB binary, exact-cap binary, oversized image, normal text/image and malformed image classification |
| A malformed image with a binary header could fall through to text mode | Run binary classification after an unsuccessful image decode; oversized image-named files open read-only as capped hex | Malformed `.png` containing NUL and text disguised as `.png` |
| Compressed image size did not bound decoded memory; BMP palette/header fields could request excessive resources | Check PNG/JPEG/GIF dimensions before full decode; cap images at 32 Mi pixels; validate BMP dimensions/palette/header before allocation | Crafted PNG pixel bomb, oversized BMP, invalid BMP palette/header, existing image scenes |
| BMP `biSizeImage` was treated as a row stride even though it describes the entire pixel array | Compute the aligned stride from width and bit depth | Nonzero-size, multi-row BMP regression and existing decoder tests |
| Profiler repeatedly linearly searched all locations/functions for every sample frame, and scanned wide sibling lists | Resolve symbols once per analysis into indexed inline chains; traverse stacks directly; index only high-fanout tree nodes; avoid sorting trivial child lists | Real pprof fixtures, inline/missing/duplicate symbol tests, mutable input regression, wide-tree recursion/aggregation checks, synthetic analysis benchmarks |
| Popped undo/redo backing-array slots retained obsolete edit strings | Clear consumed slots before shortening the stacks | Direct retained-slot regression plus undo/redo model tests |
| Profiler async test applied UI callbacks concurrently with assertions | Pump dispatched callbacks on the test's owning goroutine, matching the real UI contract | Targeted race detector run |
| Software-frame soak timing conflated race-instrumentation overhead with normal performance | Retain leak/atlas/interaction assertions under race; apply the wall-clock performance ceiling only to non-race builds | Normal soak and race soak checks |

### Refactoring boundaries

- `internal/editor/buffer_index.go`: line table maintenance and settings-sensitive geometry.
- `internal/editor/buffer_file.go`: file probing, presentation classification, bounded binary/image reads.
- `internal/editor/find.go`: search model and match geometry, separate from the code-pane element builder.
- `internal/workspace/file_search_rank.go`: pure matching/ranking and snapshot cache, separate from dialog rendering and async indexing.
- `internal/pprof/symbols.go`: analysis-local symbol resolution, without permanent mutable caches on exported profile data.
- CI now explicitly runs `go vet ./...` on Linux and Windows, alongside the existing builds and tests.

No dependency upgrades, user-setting schema changes, or broad UI redesigns are
included. The intent is smaller responsibilities with testable invariants, not
renaming or moving large unrelated portions of the application.

## Measurements

Linux amd64, Go 1.23.9, Intel Xeon 2.60 GHz, two available logical CPUs.
Model benchmarks exclude setup and deliberately use fixed operation counts.
An edit operation below includes insertion **and undo**, not an end-to-end
keystroke with language-server synchronization and rendering. The new benchmarks
can also be copied to the baseline revision for like-for-like comparison.

Medians of three runs; baseline and optimized measurements use the same
benchmark code and dependency versions. No race-instrumented tests ran during
these final measurements.

| Workload | Before | After | Allocation bytes/op before → after |
| --- | ---: | ---: | ---: |
| 20k-line edit/undo, middle | 2.332 ms | 0.104 ms (**22.5× faster**) | 1,491,049 → 120 |
| 20k-line edit/undo, end | 0.837 ms | 0.088 ms | 1,310,800 → 96 |
| 20k-line newline/undo | 2.203 ms | 0.090 ms | 1,491,064 → 8,336 |
| Ctrl+P ranking lookup, unchanged query, 20k files | 24.974 ms | 53 ns (cached) | 4,102,296 → 8 |
| Ctrl+P changed query, 20k files | 9.700 ms | 1.247 ms (**7.8× faster**) | 1,170,598 → 13,209 |
| One row's match lookup, 100k document matches | 100.053 µs | 65 ns | 496 → 0 |
| Profile tree, 3k locations / 1k samples / depth 12 | 83.710 ms | 3.210 ms (**26× faster**) | 1,769,768 → 2,107,836 |
| Profile top table, same input | 27.796 ms | 5.411 ms | 1,917,665 → 1,684,968 |
| Profile source annotation, same input | 23.093 ms | 0.969 ms | 960,384 → 727,750 |
| Software scroll frame, 20k lines | 22.167 ms | 21.856 ms | ~8.34 MB → ~8.34 MB |
| Software static frame, 20k lines, longer interleaved recheck | 21.063 ms | 20.547 ms | ~6.97 MB → ~6.97 MB |
| Software paint frame, 300 lines | 21.389 ms | 20.536 ms | ~5.82 MB → ~5.82 MB |

The cached Ctrl+P number measures only `visible()`, **not a whole dialog
frame**. Query ranking allocates 10 objects rather than the baseline's 24;
unchanged lookups still allocate the small input-string conversion. Newline
allocation includes amortized first-growth costs at the fixed 100x iteration
count. The symbol index is built per analysis, not reused between benchmark
iterations.

Frame measurements do **not** establish a significant general FPS change.
Initial short static-frame samples were 20.51 → 22.42 ms; a longer, interleaved
100-frame recheck produced the 21.06 → 20.55 ms values above, with unchanged
allocation counts. This variability is why this patch's claims concern the
large model/ranking/analysis gains, not small software-frame timing differences.
A separate 10k-input-line `bench` run measured 3.24 ms/frame for frame building
without rasterization/presentation.

The profiler index trades some temporary storage for bounded lookup time. In
particular, tree construction may allocate more total bytes despite fewer
allocations; it is not a universal memory reduction. Results are synthetic
workload measurements, not a claim of an equivalent improvement in native FPS.

The sampled software-rendered frame profile is dominated by go-gpui rasterization,
blending, text shaping, and allocation. These dependency costs are not removed
by editor-model optimizations. The existing `bench` command intentionally omits
rasterization/presentation, whereas `BenchmarkSoftwarePaint` includes them; the
two measurements must not be conflated.

## Remaining opportunities and risks

These are follow-up recommendations, **not claims that this patch fixes them**.
Some require product limits or more extensive subsystem changes.

| Priority | Area / evidence | Recommended next step |
| --- | --- | --- |
| High | Large plain-text files still read/decode synchronously in `OpenBuffer`; only binary/image reads are now bounded | Introduce a cancellable loader and a documented large-text mode/size policy; keep applying results on the UI thread. Benchmark opening minified multi-MB single lines as well as many short lines. |
| High | `Buffer.apply` still shifts trailing line starts; dirty comparison, `LineStates`, `LineBracketDepths`, and fold recomputation can traverse the document after edits | Measure end-to-end typing first, then incremental lexer/fold checkpoints and changed-line dirty accounting. Consider a piece tree/rope with indexed byte/line aggregates only if offset shifting remains material. Preserve raw-string, bracket, fold, and undo semantics with model tests. |
| High | `pprof.Parse` uses unbounded gzip decompression; local `FetchFile` reads the whole file; remote capture has an encoded-size limit but no decoded-size budget | Establish explicit encoded/decoded/sample/frame budgets, reject over-budget profiles clearly, and add gzip-bomb/large-profile tests. Cancellation should also be checked during lengthy analysis. |
| Medium | `searchBufferText`, LSP `requestLanguage`, and Git diff snapshots join whole buffers on the UI thread | Cache immutable text snapshots by revision or copy only needed buffers; enforce search limits before snapshotting; evaluate incremental LSP changes while retaining server compatibility. |
| Medium | Project-content search cancels prior jobs but may start filesystem/parser work on every key; project structure uses full Go parsing | Debounce query submission and consider a versioned content/symbol index. Measure cold disk scans separately from cached/open-buffer searches. |
| Medium | `flattenVisible` traverses expanded tree entries each frame even though row element construction is virtualized | Cache the flattened row list by tree structure/expansion revision, with explicit invalidation on refresh, rename, move, and drag/drop. |
| Medium | Markdown ASTs are revision-cached, but `renderMarkdownBlocks` and fenced-code rows build the full preview element tree | Cache block layout and virtualize block/line rendering. Benchmark long documents and large code fences, preserving selectable links and nested scrolling. |
| Medium | Terminal `pushHistory` copies rows and trims a sliding slice; `VisibleRows` allocates row copies under a mutex | Benchmark sustained output at the scrollback cap. Consider a bounded ring plus a single viewport cell allocation; preserve resize/history pullback and selection semantics. |
| Medium | Caret/FPS/loader ticks can cause full workspace invalidations even when a feature is hidden or a window is inactive | Gate updates on visibility/focus and changes; stop timers on teardown. Preserve the main-thread dispatch rule. Measure idle CPU/power separately from forced frame benchmarks. |
| Medium | `render.go`, `workspace.go`, `editor.go`, and profile UI still combine several view/lifecycle responsibilities | Extract one panel/controller at a time behind existing update/cancellation interfaces. Keep worker results immutable; do not add locks around the main-thread-owned workspace to hide ownership problems. |
| Medium | Software rasterization/text shaping dominates the sampled full-frame profile | Profile the native GPU backends on Windows and Linux before changing go-gpui. Explore retained scene/element reuse and dirty-region work upstream, with dedicated raster/text benchmarks. |
| Ongoing | Undo history is still unlimited; very long lines can generate large token/layout caches; image normalization/mip creation can temporarily hold multiple copies | Define memory budgets/eviction policies based on realistic long sessions, then test heap retention after closing tabs, trimming history, and repeated zooming. |
| Ongoing | External language servers, Delve, Git remotes, shells, and OS display drivers are workload/platform dependent | Test live integrations and cancellation on both supported native OSes. A cross-build is not a Windows runtime test. |

## Validation and limits

- `go vet ./...`: passed.
- `go build ./...`: passed on Linux.
- `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...`: passed.
- `go test ./... -count=1`: all packages passed after the final code change;
  workspace tests completed in 97.2 seconds.
- `go test -race ./internal/editor ./internal/pprof -count=1`: passed.
- Targeted workspace race suite listed below: passed, including async profile
  loading, file search/UI interaction, geometry/settings, file kinds, and the
  frame soak (169.4 seconds). The final ranking allocation cleanup was followed
  by another full normal suite and race recheck of ranking/profile-loader tests.
- `go run . --headless --out frames/performance-review`: passed its interaction
  assertions and rendered the scenario frames.
- `go test ./internal/workspace -run '^TestVisual' -count=1`: passed.
- `git diff --check`: passed.

**Full-race limitation:** the initial `go test -race ./...` run exposed the
profiler test-harness race and race-build frame-time false failure described
above, then hit Go's default ten-minute timeout during PNG rendering. Those
specific tests passed after their fixes in the targeted rerun. A complete
post-fix race-instrumented visual suite was **not** run to completion; the
passing normal full suite and targeted race results must not be described as a
full-race pass. Use the longer timeout in the reproduction commands for that
additional check.

The standard suite includes interaction and geometry regressions for tabs,
menus, drag/drop, virtualized scrolling, minimap/folds, settings/zoom, Markdown,
Git decorations, terminal, debugger, and profiler. The headless application
scenario exercises editing/undo, menus, search, terminal/project panes, debugger,
Git, language modes, and dock/scrollbar resizing.

Representative rendered screenshots were inspected for editor/tree scrolling,
find/selection, and terminal layout. The code/minimap/status-bar region of both
`review_top.png` and `review_scrolled.png` was compared with pre-change captures:
**pixel-identical**, using the crop `(301, 77, 1289, 806)` at 1.25x scale. The tree
itself changes because this working copy gained source files and generated review
frames. Review PNGs are generated under ignored `frames/performance-review/`;
large binary/profile artifacts are not added to Git.

Native Windows/Linux display interaction, GPU timing, and live gopls/Delve/remote
Git integration were not manually exercised in this display-less environment.

## Reproduction

```sh
# Standard verification (also covered by CI)
go vet ./...
go build ./...
go test ./... -count=1
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...

# Model/ranking/profiler measurements; repeat and compare medians
# (100x includes a small amortized first-capacity-growth cost for newline edits.)
go test ./internal/editor ./internal/workspace -run '^$' \
  -bench '^(BenchmarkBuffer(Edit|Newline)|BenchmarkFileSearch(Visible|Query)|BenchmarkFindMatchesOnLine)$' \
  -benchtime=100x -count=3 -benchmem
go test ./internal/pprof -run '^$' -bench '^BenchmarkProfileAnalysis$' \
  -benchtime=10x -count=3 -benchmem

# Frame building versus full software paint
go run ./bench -big 10000 -frames 1500 -cpuprofile frame-build.cpu
go test ./internal/workspace -run '^$' \
  -bench '^(BenchmarkSoftwarePaint|BenchmarkScrollFrame|BenchmarkStaticFrameLongFile)$' \
  -benchtime=30x -count=3 -benchmem -cpuprofile software.cpu
go tool pprof -top software.cpu

# Interaction scenario and screenshot generation
mkdir -p frames/performance-review
go run . --headless --out frames/performance-review
EDITOR_SHOT_DIR="$PWD/frames/performance-review" \
  go test ./internal/workspace -run '^TestVisual' -count=1

# Race checks (software rasterization/PNG encoding is very slow instrumented)
go test -race ./internal/editor ./internal/pprof -count=1
go test -race ./internal/workspace \
  -run '^(TestFileSearch|TestProjectFileSearch|TestProjectContentSearch|TestCtrlP|TestProjectSearch|TestFlameCache|TestProfile|TestApplyConfigChangesWorkspace|TestBinaryFileOpensAsHex|TestImageFileOpensInViewer|TestBMPDecoder|TestEditorFrameSoak)' \
  -timeout=10m -count=1
# Allow a substantially longer budget for the entire software visual suite:
go test -race ./... -timeout=60m -count=1
```
