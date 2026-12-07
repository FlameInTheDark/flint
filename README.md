# Flint

**A desktop code editor for Windows and Linux, built in Go with [go-gpui](https://github.com/FlameInTheDark/go-gpui).**

[Releases](https://github.com/FlameInTheDark/flint/releases) · [Quick start](#quick-start) · [Shortcuts](#shortcuts) · [Development](#development)

![Flint on Windows editing main.go, with the project tree, minimap, and Run and Debug toolbar visible](screenshot.png)

## Features

- **Edit and navigate:** syntax highlighting, a project tree, project-wide search, a command palette, and a minimap.
- **Run and debug Go:** saved launch configurations, build and test commands, and breakpoint debugging with Delve.
- **Stay in the editor:** use the integrated terminal, preview CommonMark and GitHub Flavored Markdown, and review side-by-side Git diffs.
- **Database client:** browse data sources in the **Database** right panel (right rail, Ctrl+Shift+D) — PostgreSQL, MySQL/MariaDB, SQLite, SQL Server, ClickHouse, DuckDB (via the `duckdb` CLI), MongoDB, Redis, Cassandra/ScyllaDB, and Elasticsearch/OpenSearch. Run SQL in console tabs (**Ctrl+Enter**), browse and edit tables in the data editor (filter, sort, paginate, submit cell edits), and view DDL. Passwords live in a local vault (`secrets.json`, owner-only), never in connection files; project-shared connections live in `.flint/connections.json` without secrets.
- **API client:** the **API Client** tab (right rail, Ctrl+Shift+I) manages Postman/Bruno-style collections stored as Flint `.api` files (git-friendly text format; legacy Bruno `.bru` collections still open, and Bruno/Postman export remains available). Edit requests in tabs (params, headers, body incl. form/multipart/GraphQL, auth incl. Basic/Bearer/API-key/OAuth2), send with **Ctrl+Enter** in the URL bar, inspect pretty responses, headers, cookies and assertion results, keep per-collection environments and local variables, import Postman/OpenAPI/cURL, export Postman/HAR, and run whole collections. See [the scripting & testing guide](docs/api-scripting.md) for the full script API.
- **See your work at a glance:** when a folder is a Git repository, the editor gutter draws change bars per line (green added, blue changed, a red marker where content was removed) and the project tree colors files and folders by their status with one-letter badges — modified **M**, staged **A/M**, new **U**, deleted **D**, conflicts **C**; git-ignored entries dim. Contiguous changed lines draw as one continuous bar, and the scrollbar carries colored segments for each changed region.

## Quick start

Look for prebuilt Windows or Linux archives on the [Releases page](https://github.com/FlameInTheDark/flint/releases), or run Flint from source with **Go 1.23 or later**. From the repository root:

```sh
go run .               # open the welcome screen
go run . main.go       # open a file
go run . .             # open the current folder as a project
```

Use `go build .` to build a binary. On Windows, use `go build -ldflags "-H windowsgui" .` to build a binary that opens without a console. No separate checkout of go-gpui is needed.

## Optional tools

| Install or add to `PATH` | What it enables |
| --- | --- |
| `go install golang.org/x/tools/gopls@latest` | Go completion (**Ctrl+Space**), go to definition (**Ctrl+click**), and documentation (**Ctrl+Q**). |
| `go install github.com/go-delve/delve/cmd/dlv@latest` | Go debugging with the **Debug** button or the **Run** menu. |
| `git` | View diffs and history, stage changes, commit, fetch, and push. |
| `duckdb` | Enables the DuckDB engine in the Database tool window (no pure-Go driver exists; the CLI is shelled out to). |

## Shortcuts

| Action | Shortcut |
| --- | --- |
| Save the active file | **Ctrl+S** |
| Find in the active file | **Ctrl+F** |
| Find a project file | **Ctrl+P** |
| Search text across the project | **Ctrl+Shift+F** |
| Open the command palette | **Ctrl+Shift+P** |
| Run / stop a Go task | **Shift+F10** / **Ctrl+F2** |
| Start / stop debugging | **Shift+F9** / **Shift+F5** |
| Toggle a breakpoint | **F9** |
| Toggle Database panel | **Ctrl+Shift+D** |
| Toggle API client panel | **Ctrl+Shift+I** |
| Execute SQL console / send API request | **Ctrl+Enter** (in the respective tab) |

The **Run** and **Debug** buttons each switch to **Stop** while their task or session is active. Use the **Run** menu to debug package tests or manage launch configurations. On a Markdown tab, click **Preview** to switch from source to rendered Markdown.

## Git

Open **Git Version Control** in the tool rail.

- **Review:** Click a file in **Changes** to open its side-by-side diff, or switch to **History** for recent commits on the current branch.
- **Stage and commit:** Use the checkboxes to stage or unstage files, or click **Stage All**. In the message box, **Enter** inserts a newline; **Ctrl+Enter** or **Commit** commits only staged changes.
- **Fetch and push:** **Fetch** updates remote-tracking information without modifying local files. **Push** sends the current branch to its upstream; on a first push, Flint uses `origin` or the only configured remote and sets the upstream. **Commit & Push** keeps the local commit if the push fails.
- **Working-tree decorations:** whenever the open folder is a repository, every open file's gutter shows what changed against the last commit — a green bar for added lines, a blue bar for changed lines, and a red marker on the line where removed content lands. Contiguous changed lines of one kind merge into a single continuous bar (a changed block reads as one strip, never a stack of per-line stubs), and the vertical scrollbar draws colored segments at each changed region's document position — green added, blue changed, red removed — so deep scrolls show where the work lives. Bars update live while you type and re-base after a commit. In the project tree, files carry their status letter and color, folders inherit the worst status below them, and git-ignored entries are dimmed. Both refresh on saves, after Git actions, and via the tree's refresh button.
- **Tree VCS context menu:** right-clicking a file or folder inside a repository offers **Add to .gitignore** (writes the repo-relative path — directories get a trailing slash — creating `.gitignore` when missing; the entry goes dim and the item disables once present), plus **Stage**, **Unstage**, and **Discard Changes…** (with a confirmation; only unstaged working-tree changes, untracked files are never deleted). Items enable per the node's current status, and every action runs off the UI thread like the rest of the Git plumbing.

Flint uses your Git configuration, credential helper, and SSH agent. Set up authentication outside Flint if needed. Flint does not force-push when a push is rejected.

## Database

Open **Database** on the right side (right-rail icon or **Ctrl+Shift+D**) — an IntelliJ-style structure dock with the schema tree on top and the selected object's detail below. Add a data source with **+** and connect; expand a connection to browse schemas, tables and views, click a table to open its data in an editor tab, right-click for DDL and console actions. The panel width drags from its left edge.

- **Consoles:** one tab per connection/schema. **Ctrl+Enter** runs the selection (or every statement in the editor — strings, comments and PostgreSQL dollar-quoting are respected). Results land in a grid under the editor with per-statement summaries; history is kept per connection. MongoDB consoles accept `db.coll.find({...})` / `aggregate(...)`, Redis consoles take one command per line set, and Elasticsearch consoles take Query DSL JSON or a `POST /index/_search` request line.
- **Data editor:** server-side filtering (`WHERE` fragment), sorting, and pagination; double-click a cell to edit, then **Submit** to apply generated `UPDATE`/`DELETE` statements keyed by primary key. Views and non-SQL engines are read-only in the grid.
- **Connections** are stored in `~/.go-gpui/editor/connections.json`; passwords go to the owner-only vault next to it and are referenced, never embedded. Profiles marked *Share with project* also appear in `.flint/connections.json` (secret-free, safe to commit).
- Engines are pure-Go drivers (PostgreSQL via pgx, MySQL, SQLite via modernc, SQL Server, ClickHouse, MongoDB, Redis, Cassandra) except DuckDB, which shells out to the `duckdb` CLI when present. Read-only profiles reject write statements.

## API client

Open **API Client** as an editor tab (right-rail icon or **Ctrl+Shift+I**): collections sidebar on the left with a prominent **+ New Request** button, selected-request summary and history on the right. Requests open as editor tabs with the response docked on the right side of the request pane. A collection is a folder of Flint `.api` requests (plus `collection.api` inheritance and an `environments/` folder; legacy Bruno `.bru` collections still open) — open any collection folder, create requests from the tree, or import:

- **Requests:** method + URL bar (**Ctrl+Enter** sends), Params (query/path), Headers, Body (raw, form, multipart, GraphQL, file), Auth (Basic, Bearer, API key in header/query, OAuth2 client-credentials/password), Scripts & Tests — full JavaScript via ekuma (vars with has/unset, request mutation, sendRequest, response objects, chai-style expect/assert, crypto and XML helpers; collection/folder inherited scripts run around the request's own, including in collection runs) — and per-request Settings (timeout, redirects, TLS verification). **Ctrl+S** writes the `.api` file.
- **Variables:** `{{name}}` templates resolve through process env → Local (per project, never written to files) → collection/folder vars → the selected environment → request vars. Post-response vars capture `{{res.body.path}}`-style values back into Local. Secret environment variables live in the vault by name.
- **Responses:** status/time/size line, pretty or raw body, headers, cookies, declarative assertion results, and a small console log. Sent requests land in History.
- **Import/export:** Postman Collection v2.1, OpenAPI 3.x, and pasted cURL commands import; collections export back to Postman JSON and sessions to HAR. **Run** executes a whole collection or folder sequentially with a pass/fail summary.

## Settings

Flint reuses the former editor's settings and language-server configuration in `~/.go-gpui/editor`. Set `GO_GPUI_CONFIG_DIR` to use a different directory.

## Development

```sh
go test ./...
go run . --headless --out frames
go run ./bench -big 10000 -frames 1500 -cpuprofile frame-build.cpu
go test ./internal/workspace -run '^$' -bench '^BenchmarkSoftwarePaint$' -benchmem
```

The headless mode drives the editor without a display and writes PNGs. Terminal integration tests require `sh`; Windows terminal tests also exercise ConPTY.

See the [performance and refactoring review](docs/performance.md) for measured bottlenecks, implemented optimizations, remaining opportunities, and reproducible benchmark commands.

If you're modifying both projects at once, keep them in sibling directories and create an optional local workspace from Flint:

```sh
go work init . ../go-gpui
```

Flint ignores workspace files. Set `GOWORK=off` to build against the published dependency, as CI does.

## Windows application icon

The application icon lives in [`internal/ui/assets/appicon.svg`](internal/ui/assets/appicon.svg). It is used in two places:

- **Title bar** — `internal/ui/appicon.go` renders the artwork precisely (per-shape path rasterization with per-pixel linear-gradient evaluation, because the gpui `Svg` element drops linear gradients with more than two stops) and `renderTitleBar` places `ui.AppIcon(20)` next to the window title.
- **Windows executable** — `winres/winres.json` feeds [go-winres](https://github.com/tc-hib/go-winres), which generates `rsrc_windows_<arch>.syso` object files that the Go linker embeds into `flint.exe` (icon group with 16–256 px sizes, version info and a per-monitor-v2 DPI manifest). The CI workflow runs `go-winres make` before each Windows build and stamps the release tag into the version resource; the generated `.syso` files are not committed.

The pre-rasterized PNG sizes (`internal/ui/assets/icons/flint_*.png`) and `flint.ico` are generated from the SVG renderer; regenerate them after artwork changes with:

```sh
FLINT_APPICON_OUT=internal/ui/assets/icons go test ./internal/ui -run TestAppIconSizesRender
python3 scripts/build_ico.py internal/ui/assets/icons  # assemble flint.ico (needs Pillow)
```

`go-winres` was chosen over [akavel/rsrc](https://github.com/akavel/rsrc) because it accepts plain PNGs, keeps icon + version + manifest in one JSON, and actively supports amd64/386/arm64; `rsrc` is low-maintenance since 2021 and only consumes `.ico` files (the committed `flint.ico` would work with it too, via `rsrc -ico flint.ico -o rsrc_windows_amd64.syso`).

## Release process

Successful pushes to `main`, including merges, use semantic-release and [Conventional Commits](https://www.conventionalcommits.org/) to decide whether to tag and publish a release. The first release needs a release-triggering commit, such as `feat: launch Flint`.

After a release is published, the same workflow builds from the exact tag and attaches archives for **Linux and Windows** on **amd64 and arm64**, with SHA-256 checksums. macOS isn't packaged because go-gpui has no native macOS backend. If a packaging job fails after the release was created, rerun the failed jobs rather than starting a new release.

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
