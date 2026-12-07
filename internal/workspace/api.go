package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/FlameInTheDark/flint/internal/apiclient"
	"github.com/FlameInTheDark/flint/internal/config"
	"github.com/FlameInTheDark/flint/internal/editor"
	"github.com/FlameInTheDark/flint/internal/secrets"
	"github.com/FlameInTheDark/flint/internal/ui"
	"github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/gpui"
)

// apiState is the API client tool window state.
type apiState struct {
	collection     *apiclient.Collection
	collectionRoot string
	envName        string // "" = first environment; "Local" = local vars only
	localVars      map[string]string
	localSecrets   map[string]bool
	localLoadedFor string
	jar            http.CookieJar
	history        []apiclient.HistoryEntry
	historyLoaded  bool
	expanded       map[string]bool
	selected       string // selected request file path (tree highlight)
	selectedFolder string // selected folder dir for "+ New Request" ("" = root)
	status         string
	filterInput    ui.InputState
	filterFocus    gpui.FocusHandle
	treeScroll     *elements.ScrollHandle
	treeTop        float32
	treeLeft       float32
	treeWidth      float32 // bottom-panel tree section width (0 = 320)
	autoRoot       string  // last project root probed for an API collection
	running        string  // runner label while a run is in flight
}

type kvRow struct {
	key, val   ui.InputState
	keyF, valF gpui.FocusHandle
	enabled    bool
	typ        string // param type (query|path) — headers ignore
}

type partRow struct {
	key, val, file    ui.InputState
	keyF, valF, fileF gpui.FocusHandle
	enabled           bool
	isFile            bool
}

type assertRow struct {
	kind, op             string
	header, val, path    ui.InputState
	headerF, valF, pathF gpui.FocusHandle
	opInput              *ui.InputState
}

// apiTabState is one request tab's editor state. The ui.InputState rows
// are the editing surface; syncToRequest collects them into req on
// send/save (the settings panel's live-input pattern).
type apiTabState struct {
	req            *apiclient.Request
	collectionRoot string
	chainAuth      []*apiclient.Auth   // nearest folder first, collection last
	chainHeaders   []apiclient.KV      // collection → folder order (low first)
	chainVarMaps   []map[string]string
	chainScripts   []apiclient.Scripts // collection -> folders, outer first // low → high precedence

	subTab     string
	respSub    string
	resp       *apiclient.Response
	respErr    string
	assertions []apiclient.Assertion
	running    bool
	cancel     context.CancelFunc
	consoleLog []string
	dirty      bool

	method     string
	urlInput   ui.InputState
	urlFocus   gpui.FocusHandle
	paramRows  []kvRow
	headerRows []kvRow
	formRows   []kvRow
	partRows   []partRow
	assertRows []assertRow

	authKind   string
	authInputs map[string]*ui.InputState
	authFocus  map[string]gpui.FocusHandle

	bodyKind        string
	bodyEd          *bodyEditorState // raw body (highlighted editor buffer)
	gqlEd           *bodyEditorState // GraphQL query
	gqlVarsEd       *bodyEditorState // GraphQL variables (JSON)
	bodyContentType string           // raw mime type (selector + custom)
	bodyErr         string           // last format error, shown under the ct row
	fileInput       ui.InputState
	fileFocus       gpui.FocusHandle
	scriptPreEd  *bodyEditorState // pre-request script (JS editor)
	scriptPostEd *bodyEditorState // post-response script (JS editor)
	testsEd      *bodyEditorState // tests script (JS editor)
	scriptTab    string           // scripts sub-tab: pre|post|tests|assertions
	timeoutInput    ui.InputState
	timeoutFocus    gpui.FocusHandle
	followRedirects bool
	encodeURL       bool
	insecureVerify  bool

	respScroll *elements.ScrollHandle
	respTop    float32
	respLeft   float32
	respPretty bool
	respEd         *bodyEditorState // response viewer buffer (selectable text)
	respText       string           // last text synced into respEd
	respTabsScroll *elements.ScrollHandle
	respTabsLeft   float32

	// Response pane layout: "side" (right, default) or "stacked"
	// (below the request). Split sizes are per-layout pixel sizes
	// (0 = default ratio); the splitter drag writes them live.
	respLayout       string
	respSplitSide    float32
	respSplitStacked float32
	splitDrag        bool
	splitStartPos    float32
	splitStartSize   float32
}

// bodyEditorState is one embedded editor buffer (raw body / GraphQL
// query / variables) with its own scroll + focus state, rendered via
// editor.RenderPane so bodies get real syntax highlighting, line
// numbers, undo and smart pairs instead of a plain text area.
type bodyEditorState struct {
	buf     *editor.Buffer
	scrollF float32
	scrollX float32
	focus   gpui.FocusHandle
}

func (pes *bodyEditorState) text() string {
	if pes == nil || pes.buf == nil {
		return ""
	}
	return pes.buf.Text()
}

func newBodyEditorState(name, text, lang string) *bodyEditorState {
	buf := editor.NewBuffer("", name, text)
	buf.LangOverride = lang
	return &bodyEditorState{buf: buf, focus: gpui.NewFocusHandle()}
}

// rawContentType describes one selectable raw-body content type.
type rawContentType struct {
	id, label, mime, lang string
}

var rawContentTypes = []rawContentType{
	{"json", "JSON", "application/json", "json"},
	{"xml", "XML", "application/xml", "xml"},
	{"html", "HTML", "text/html", "html"},
	{"text", "Text", "text/plain", "text"},
}

// langForContentType maps a MIME type to the editor highlighting language.
func langForContentType(mime string) string {
	m := strings.ToLower(strings.Split(mime, ";")[0])
	m = strings.TrimSpace(m)
	switch {
	case m == "application/json" || strings.HasSuffix(m, "+json"):
		return "json"
	case m == "application/xml" || strings.HasSuffix(m, "+xml") || m == "text/xml":
		return "xml"
	case m == "text/html":
		return "html"
	}
	if strings.Contains(m, "json") {
		return "json"
	}
	if strings.Contains(m, "xml") {
		return "xml"
	}
	if strings.Contains(m, "html") {
		return "html"
	}
	return "text"
}

// contentTypeLabel renders the selector label for a MIME type.
func contentTypeLabel(mime string) string {
	for _, o := range rawContentTypes {
		if o.mime == mime {
			return o.label
		}
	}
	if mime == "" {
		return "Text"
	}
	return mime
}

// inferContentType guesses a raw body's MIME type from its content.
func inferContentType(text string) string {
	t := strings.TrimSpace(text)
	if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
		return "application/json"
	}
	if strings.HasPrefix(t, "<") {
		lower := strings.ToLower(t)
		if strings.Contains(lower, "<html") || strings.Contains(lower, "<!doctype html") {
			return "text/html"
		}
		return "application/xml"
	}
	return "text/plain"
}

func (ws *Workspace) ensureAPIState() {
	if ws.api.expanded == nil {
		ws.api.expanded = map[string]bool{}
	}
	if ws.api.localVars == nil {
		ws.api.localVars = map[string]string{}
	}
	if ws.api.localSecrets == nil {
		ws.api.localSecrets = map[string]bool{}
	}
	if !ws.api.filterFocus.IsValid() {
		ws.api.filterFocus = gpui.NewFocusHandle()
	}
	if ws.api.treeScroll == nil {
		ws.api.treeScroll = elements.NewScrollHandle()
	}
	root := ws.apiRoot()
	if !ws.api.historyLoaded {
		ws.api.history = apiclient.LoadHistory(root)
		ws.api.historyLoaded = true
	}
	if ws.api.localLoadedFor != root {
		ws.loadAPILocal(root)
		ws.api.localLoadedFor = root
	}
}

func (ws *Workspace) apiRoot() string {
	if ws.Root != "" {
		return ws.Root
	}
	if ws.api.collectionRoot != "" {
		return ws.api.collectionRoot
	}
	if b := ws.Buf(); b != nil && b.Path != "" {
		return filepath.Dir(b.Path)
	}
	if cwd, err := os.Getwd(); err == nil {
		return cwd
	}
	return "."
}

func (ws *Workspace) apiJar() http.CookieJar {
	if ws.api.jar == nil {
		ws.api.jar = apiclient.NewCookieJar()
	}
	return ws.api.jar
}

// selectedEnv resolves the panel's environment selection. "Local" is
// the pseudo-environment of unsaved local variables — unless a real
// environment file is literally named Local, which then wins.
func (ws *Workspace) selectedAPIEnv() *apiclient.Environment {
	c := ws.api.collection
	if c == nil {
		return nil
	}
	name := ws.api.envName
	if name == "Local" {
		return c.EnvironmentByName("Local") // nil when no such env file
	}
	if name != "" {
		if e := c.EnvironmentByName(name); e != nil {
			return e
		}
	}
	if len(c.Environments) > 0 {
		return c.Environments[0]
	}
	return nil
}

// apiScopes builds the variable stack for a send:
// process env → local → collection → folders → environment → request.
func (ws *Workspace) apiScopes(st *apiTabState) apiclient.Scopes {
	var scopes apiclient.Scopes
	// Process env (lowest).
	proc := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			proc[k] = v
		}
	}
	scopes = append(scopes, proc)
	// Local vars (secrets resolved from the vault on demand).
	local := map[string]string{}
	for k, v := range ws.api.localVars {
		local[k] = v
	}
	for name := range ws.api.localSecrets {
		if s, err := secrets.Resolve(ws.dbVault(), apiclient.EnvironmentSecretKey(ws.api.collectionName(), "Local", name)); err == nil {
			local[name] = s
		}
	}
	scopes = append(scopes, local)
	// Environment file secrets likewise.
	if env := ws.selectedAPIEnv(); env != nil {
		m := apiclient.EnvToMap(env)
		for name, v := range env.Vars {
			if v.Secret {
				if s, err := secrets.Resolve(ws.dbVault(), apiclient.EnvironmentSecretKey(ws.api.collectionName(), env.Name, name)); err == nil {
					m[name] = s
				}
			}
		}
		scopes = append(scopes, m)
	}
	if st != nil {
		scopes = append(scopes, st.chainVarMaps...)
		if st.req != nil {
			scopes = append(scopes, apiclient.MergeKV(st.req.VarsPreRequest))
		}
	}
	return scopes
}

func (a *apiState) collectionName() string {
	if a.collection != nil && a.collection.Name != "" {
		return a.collection.Name
	}
	return "collection"
}

// --- local vars persistence ---

func apiLocalPath(root string) string {
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(config.Dir(), "projects", fmt.Sprintf("api-local-%x.json", sum[:8]))
}

type apiLocalFile struct {
	Vars        map[string]string `json:"vars"`
	SecretNames []string          `json:"secret_names,omitempty"`
}

func (ws *Workspace) loadAPILocal(root string) {
	ws.api.localVars = map[string]string{}
	ws.api.localSecrets = map[string]bool{}
	data, err := os.ReadFile(apiLocalPath(root))
	if err != nil {
		return
	}
	var f apiLocalFile
	if json.Unmarshal(data, &f) == nil {
		if f.Vars != nil {
			ws.api.localVars = f.Vars
		}
		for _, n := range f.SecretNames {
			ws.api.localSecrets[n] = true
		}
	}
}

func (ws *Workspace) saveAPILocal() {
	f := apiLocalFile{Vars: ws.api.localVars}
	for n := range ws.api.localSecrets {
		f.SecretNames = append(f.SecretNames, n)
	}
	path := apiLocalPath(ws.apiRoot())
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	if data, err := json.MarshalIndent(f, "", "  "); err == nil {
		_ = os.WriteFile(path, append(data, '\n'), 0o644)
	}
}

// --- collection loading ---

// ensureAPIAutoCollection loads the project's API collection when
// one sits in a conventional place — a saved collection root, a
// .flint/api folder inside the project, or an api/ folder holding
// .api files (legacy .bru too) — so opening the API Client on a project that already
// has APIs needs no manual folder pick. Runs once per root.
func (ws *Workspace) ensureAPIAutoCollection() {
	ws.ensureAPIState()
	if ws.api.collection != nil {
		return
	}
	root := ws.Root
	if root == "" {
		return
	}
	if ws.api.autoRoot == root {
		return
	}
	ws.api.autoRoot = root
	candidates := []string{}
	if ws.api.collectionRoot != "" {
		candidates = append(candidates, ws.api.collectionRoot)
	}
	candidates = append(candidates,
		filepath.Join(root, ".flint", "api"),
		filepath.Join(root, ".flint", "apis"),
		filepath.Join(root, ".flint", "bruno"),
		filepath.Join(root, "api"),
	)
	for _, dir := range candidates {
		if dir == "" {
			continue
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		// The generic api/ folder only counts when it actually
		// holds Flint .api (or legacy .bru) files; the .flint spots are intentional.
		if dir == filepath.Join(root, "api") && !dirHasAPIRequests(dir, 3) {
			continue
		}
		if err := ws.loadAPICollection(dir); err == nil && ws.api.collection != nil {
			return
		}
	}
}

// dirHasAPIRequests reports whether dir contains a .api (or legacy .bru)\n// file within depth levels.
func dirHasAPIRequests(dir string, depth int) bool {
	if depth < 0 {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() {
			if dirHasAPIRequests(filepath.Join(dir, e.Name()), depth-1) {
				return true
			}
			continue
		}
		lowerName := strings.ToLower(e.Name())
		if strings.HasSuffix(lowerName, ".bru") || strings.HasSuffix(lowerName, ".api") {
			return true
		}
	}
	return false
}

func (ws *Workspace) loadAPICollection(root string) error {
	c, err := apiclient.LoadCollection(root)
	if err != nil {
		return err
	}
	ws.api.collection = c
	ws.api.collectionRoot = root
	ws.api.jar = nil // cookies are per collection session
	return nil
}

func (ws *Workspace) reloadAPICollection() {
	if ws.api.collectionRoot == "" {
		return
	}
	_ = ws.loadAPICollection(ws.api.collectionRoot)
}

// findChain locates a request file in the active collection and builds
// its inheritance chain (auth nearest-first, headers/vars low→high).
func (ws *Workspace) findAPIChain(path string) (auths []*apiclient.Auth, headers []apiclient.KV, varMaps []map[string]string, scriptSets []apiclient.Scripts) {
	c := ws.api.collection
	if c == nil {
		return nil, nil, nil, nil
	}
	headers = append(headers, c.Headers...)
	if c.Auth != nil {
		auths = append(auths, c.Auth) // placeholder, reordered below
	}
	varMaps = append(varMaps, apiclient.MergeKV(c.Vars))
	if c.Scripts.PreRequest != "" || c.Scripts.PostResponse != "" || c.Scripts.Tests != "" {
		scriptSets = append(scriptSets, c.Scripts)
	}
	foundAuths := auths
	var walkFolders func(items []apiclient.Item, folderChain []*apiclient.Folder) bool
	walkFolders = func(items []apiclient.Item, folderChain []*apiclient.Folder) bool {
		for _, it := range items {
			if it.Request != nil && sameFilePath(it.Request.FilePath, path) {
				// folderChain is outermost→innermost.
				foundAuths = nil
				for i := len(folderChain) - 1; i >= 0; i-- {
					if folderChain[i].Auth != nil {
						foundAuths = append(foundAuths, folderChain[i].Auth)
					}
				}
				if c.Auth != nil {
					foundAuths = append(foundAuths, c.Auth)
				}
				auths = foundAuths
				for _, f := range folderChain {
					headers = append(headers, f.Headers...)
					varMaps = append(varMaps, apiclient.MergeKV(f.Vars))
					if f.Scripts.PreRequest != "" || f.Scripts.PostResponse != "" || f.Scripts.Tests != "" {
						scriptSets = append(scriptSets, f.Scripts)
					}
				}
				return true
			}
			if it.Folder != nil {
				if walkFolders(it.Folder.Items, append(folderChain, it.Folder)) {
					return true
				}
			}
		}
		return false
	}
	walkFolders(c.Items, nil)
	return auths, headers, varMaps, scriptSets
}

// --- tab lifecycle ---

func (ws *Workspace) ensureAPITabs() {
	if ws.apiTabs == nil {
		ws.apiTabs = map[*editor.Buffer]*apiTabState{}
	}
}

func (ws *Workspace) apiTabFor(buf *editor.Buffer) *apiTabState {
	if ws.apiTabs == nil {
		return nil
	}
	return ws.apiTabs[buf]
}

func (ws *Workspace) closeAPITab(buf *editor.Buffer) {
	st := ws.apiTabs[buf]
	if st == nil {
		return
	}
	if st.cancel != nil {
		st.cancel()
	}
	delete(ws.apiTabs, buf)
}

func (ws *Workspace) openAPIFile(path string) {
	ws.ensureAPITabs()
	ws.ensureAPIState()
	for i, b := range ws.Buffers {
		if sameFilePath(b.Path, path) {
			ws.Active = i
			return
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		ws.SetPromptError(err.Error())
		return
	}
	req, err := apiclient.ParseBruRequest(string(data))
	if err != nil {
		ws.SetPromptError("Parsing " + filepath.Base(path) + ": " + err.Error())
		return
	}
	req.FilePath = path
	if req.Name == "" {
		req.Name = strings.TrimSuffix(strings.TrimSuffix(filepath.Base(path), ".api"), ".bru")
	}
	ws.openAPITab(req, path)
}

// openAPITab creates the tab for a parsed request backed by file path.
func (ws *Workspace) openAPITab(req *apiclient.Request, path string) {
	ws.ensureAPITabs()
	buf := editor.NewBuffer(path, req.Name, "")
	buf.Kind = editor.KindAPIRequest
	ws.addBuffer(buf)
	st := newAPITabState(ws, req, path)
	ws.apiTabs[buf] = st
	ws.api.selected = path
}

func newAPITabState(ws *Workspace, req *apiclient.Request, path string) *apiTabState {
	auths, headers, varMaps, scriptSets := ws.findAPIChain(path)
	st := &apiTabState{
		req:            req,
		collectionRoot: filepath.Dir(path),
		chainAuth:      auths,
		chainHeaders:   headers,
		chainVarMaps:   varMaps,
		chainScripts:   scriptSets,
		subTab:         "params",
		respSub:        "body",
		method:         strings.ToUpper(req.Method),
		authKind:       "",
		authInputs:     map[string]*ui.InputState{},
		authFocus:      map[string]gpui.FocusHandle{},
		respScroll:     elements.NewScrollHandle(),
		respPretty:     true,
	}
	if req.Auth != nil {
		st.authKind = string(req.Auth.Type)
	}
	st.urlInput.Set(req.URL)
	st.urlFocus = gpui.NewFocusHandle()
	st.fileInput.Set(req.Body.FilePath)
	st.fileFocus = gpui.NewFocusHandle()
	st.timeoutInput.Set(strconv.Itoa(req.TimeoutMs))
	st.timeoutFocus = gpui.NewFocusHandle()
	st.followRedirects = true
	if req.FollowRedirects != nil {
		st.followRedirects = *req.FollowRedirects
	}
	st.encodeURL = req.EncodeURL
	st.insecureVerify = req.InsecureVerify
	st.bodyKind = string(req.Body.Kind)


	st.paramRows = paramRowsOf(req.Params)
	st.headerRows = kvRowsOf(req.Headers)
	st.formRows = kvRowsOf(req.Body.Form)
	for _, part := range req.Body.Multipart {
		r := partRow{enabled: part.Enabled, isFile: part.Type == "file"}
		r.key.Set(part.Key)
		r.val.Set(part.Value)
		r.file.Set(part.FilePath)
		r.keyF = gpui.NewFocusHandle()
		r.valF = gpui.NewFocusHandle()
		r.fileF = gpui.NewFocusHandle()
		st.partRows = append(st.partRows, r)
	}
	for _, a := range req.Assertions {
		r := assertRow{kind: a.Kind, op: a.Operator}
		r.header.Set(a.Header)
		r.val.Set(a.Value)
		r.path.Set(a.Path)
		r.headerF = gpui.NewFocusHandle()
		r.valF = gpui.NewFocusHandle()
		r.pathF = gpui.NewFocusHandle()
		st.assertRows = append(st.assertRows, r)
	}
	authField := func(name, val string) {
		in := &ui.InputState{}
		in.Set(val)
		st.authInputs[name] = in
		st.authFocus[name] = gpui.NewFocusHandle()
	}
	if req.Auth != nil {
		authField("username", req.Auth.Username)
		authField("password", req.Auth.Password)
		authField("token", req.Auth.Token)
		authField("key", req.Auth.Key)
		authField("value", req.Auth.Value)
		authField("in", req.Auth.In)
		authField("token_url", req.Auth.TokenURL)
		authField("client_id", req.Auth.ClientID)
		authField("client_secret", req.Auth.ClientSecret)
		authField("scope", req.Auth.Scope)
		authField("grant_type", req.Auth.GrantType)
	}
	rawText := req.Body.Content
	gqlText := ""
	if req.Body.Kind == apiclient.BodyGraphQL {
		gqlText = req.Body.Content
		rawText = ""
	}
	st.bodyContentType = req.Body.ContentType
	if st.bodyContentType == "" {
		st.bodyContentType = inferContentType(rawText)
	}
	st.bodyEd = newBodyEditorState("body", rawText, langForContentType(st.bodyContentType))
	st.gqlEd = newBodyEditorState("query.graphql", gqlText, "text")
	st.gqlVarsEd = newBodyEditorState("variables.json", req.Body.Variables, "json")
	st.scriptPreEd = newBodyEditorState("pre-request.js", req.ScriptPreRequest, "javascript")
	st.scriptPostEd = newBodyEditorState("post-response.js", req.ScriptPostResponse, "javascript")
	st.testsEd = newBodyEditorState("tests.js", req.Tests, "javascript")
	st.scriptTab = "pre"
	if req.ScriptPreRequest == "" && req.ScriptPostResponse != "" {
		st.scriptTab = "post"
	} else if req.ScriptPreRequest == "" && req.ScriptPostResponse == "" && req.Tests != "" {
		st.scriptTab = "tests"
	}
	return st
}

func paramRowsOf(params []apiclient.Param) []kvRow {
	var out []kvRow
	for _, p := range params {
		r := kvRow{enabled: p.Enabled, typ: p.Type}
		if r.typ == "" {
			r.typ = "query"
		}
		r.key.Set(p.Key)
		r.val.Set(p.Value)
		r.keyF = gpui.NewFocusHandle()
		r.valF = gpui.NewFocusHandle()
		out = append(out, r)
	}
	return out
}

func kvRowsOf(kvs []apiclient.KV) []kvRow {
	var out []kvRow
	for _, kv := range kvs {
		r := kvRow{enabled: kv.Enabled}
		r.key.Set(kv.Key)
		r.val.Set(kv.Value)
		r.keyF = gpui.NewFocusHandle()
		r.valF = gpui.NewFocusHandle()
		out = append(out, r)
	}
	return out
}

func newKVRow(typ string) kvRow {
	return kvRow{enabled: true, typ: typ, keyF: gpui.NewFocusHandle(), valF: gpui.NewFocusHandle()}
}

// syncToRequest collects every input row into st.req.
func (st *apiTabState) syncToRequest() {
	req := st.req
	if st.method != "" {
		req.Method = strings.ToUpper(strings.TrimSpace(st.method))
	}
	if req.Method == "" {
		req.Method = "GET"
	}
	req.URL = st.urlInput.String()
	// Params.
	req.Params = nil
	for _, r := range st.paramRows {
		k := strings.TrimSpace(r.key.String())
		if k == "" && r.val.String() == "" {
			continue
		}
		typ := r.typ
		if typ == "" {
			typ = "query"
		}
		req.Params = append(req.Params, apiclient.Param{Key: k, Value: r.val.String(), Type: typ, Enabled: r.enabled})
	}
	req.Headers = rowsToKVs(st.headerRows)
	// Auth.
	auth := &apiclient.Auth{Type: apiclient.AuthKind(st.authKind)}
	get := func(name string) string {
		if in, ok := st.authInputs[name]; ok && in != nil {
			return in.String()
		}
		return ""
	}
	auth.Username = get("username")
	auth.Password = get("password")
	auth.Token = get("token")
	auth.Key = get("key")
	auth.Value = get("value")
	auth.In = get("in")
	auth.TokenURL = get("token_url")
	auth.ClientID = get("client_id")
	auth.ClientSecret = get("client_secret")
	auth.Scope = get("scope")
	auth.GrantType = get("grant_type")
	req.Auth = auth
	// Body.
	req.Body.Kind = apiclient.BodyKind(st.bodyKind)
	req.Body.Form = nil
	req.Body.Multipart = nil
	switch req.Body.Kind {
	case apiclient.BodyRaw:
		req.Body.Content = st.bodyEd.text()
		req.Body.ContentType = st.bodyContentType
	case apiclient.BodyGraphQL:
		req.Body.Content = st.gqlEd.text()
		req.Body.Variables = st.gqlVarsEd.text()
	case apiclient.BodyForm:
		req.Body.Form = rowsToKVs(st.formRows)
	case apiclient.BodyMultipart:
		for _, r := range st.partRows {
			k := strings.TrimSpace(r.key.String())
			if k == "" {
				continue
			}
			part := apiclient.MultipartPart{Key: k, Enabled: r.enabled, Type: "text", Value: r.val.String()}
			if r.isFile {
				part.Type = "file"
				part.FilePath = r.file.String()
				part.Value = ""
			}
			req.Body.Multipart = append(req.Body.Multipart, part)
		}
	case apiclient.BodyFile:
		req.Body.FilePath = st.fileInput.String()
	}
	// Scripts/tests (editor buffers).
	if st.scriptPreEd != nil {
		req.ScriptPreRequest = st.scriptPreEd.text()
	}
	if st.scriptPostEd != nil {
		req.ScriptPostResponse = st.scriptPostEd.text()
	}
	if st.testsEd != nil {
		req.Tests = st.testsEd.text()
	}
	// Assertions.
	req.Assertions = nil
	for _, r := range st.assertRows {
		if r.kind == "" {
			continue
		}
		op := r.op
		if r.opInput != nil && r.opInput.String() != "" {
			op = r.opInput.String()
		}
		req.Assertions = append(req.Assertions, apiclient.Assertion{
			Kind: r.kind, Header: r.header.String(), Operator: op,
			Value: r.val.String(), Path: r.path.String(),
		})
	}
	// Settings.
	if n, err := strconv.Atoi(strings.TrimSpace(st.timeoutInput.String())); err == nil {
		req.TimeoutMs = n
	}
	follow := st.followRedirects
	req.FollowRedirects = &follow
	req.EncodeURL = st.encodeURL
	req.InsecureVerify = st.insecureVerify
}

func contentTypeOf(req *apiclient.Request) string { return req.Body.ContentType }

func rowsToKVs(rows []kvRow) []apiclient.KV {
	var out []apiclient.KV
	for _, r := range rows {
		k := strings.TrimSpace(r.key.String())
		if k == "" && r.val.String() == "" {
			continue
		}
		out = append(out, apiclient.KV{Key: k, Value: r.val.String(), Enabled: r.enabled})
	}
	return out
}

func (st *apiTabState) markDirty(buf *editor.Buffer) {
	st.dirty = true
	buf.Dirty = true
}

// saveAPITab syncs inputs and writes the request file (.api native).
func (ws *Workspace) saveAPITab(buf *editor.Buffer) {
	st := ws.apiTabFor(buf)
	if st == nil {
		return
	}
	st.syncToRequest()
	if buf.Path == "" {
		ws.SetPromptError("Request is not backed by a file — create it from the API panel")
		return
	}
	if err := apiclient.SaveRequestFile(st.req, buf.Path); err != nil {
		ws.SetPromptError(err.Error())
		return
	}
	st.dirty = false
	buf.Dirty = false
	buf.Name = st.req.Name
	ws.reloadAPICollection()
}

// --- sending ---

func (ws *Workspace) sendAPITab(buf *editor.Buffer, update updateFn, w *gpui.Window) {
	if update == nil {
		update = func(f func(*Workspace)) { f(ws) }
	}
	st := ws.apiTabFor(buf)
	if st == nil || st.running {
		return
	}
	ws.ensureAPIState()
	st.syncToRequest()
	// Snapshot for the goroutine (inputs keep changing on the UI thread).
	reqSnap := *st.req
	merged := reqSnap
	merged.Headers = append(append([]apiclient.KV{}, st.chainHeaders...), reqSnap.Headers...)
	scopes := ws.apiScopes(st)
	baseVars := map[string]string{}
	for _, sc := range scopes {
		for k, v := range sc {
			baseVars[k] = v
		}
	}
	authChain := st.chainAuth
	jar := ws.apiJar()
	root := ws.apiRoot()
	if ws.api.collectionRoot != "" {
		root = ws.api.collectionRoot
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	st.cancel = cancel
	st.running = true
	st.resp = nil
	st.respErr = ""
	st.consoleLog = append(st.consoleLog, fmt.Sprintf("> %s %s", reqSnap.Method, reqSnap.URL))
	dispatch := ws.dispatch
	finish := func(resp *apiclient.Response, err error, out apiclient.ScriptOutcome) {
		cancel()
		_ = resp
		testsCopy := reqSnap
		_ = testsCopy
		update(func(s *Workspace) {
			cur := s.apiTabFor(buf)
			if cur == nil {
				return
			}
			cur.running = false
			cur.cancel = nil
			cur.resp = resp
			if err != nil {
				cur.respErr = err.Error()
				cur.consoleLog = append(cur.consoleLog, out.PreLogs...)
				cur.consoleLog = append(cur.consoleLog, "Error: "+err.Error())
			} else {
				cur.consoleLog = append(cur.consoleLog, out.PreLogs...)
				cur.consoleLog = append(cur.consoleLog, fmt.Sprintf("< %s in %s", resp.Status, resp.Elapsed.Round(time.Millisecond)))
				cur.assertions = apiclient.Evaluate(&reqSnap, resp)
				cur.consoleLog = append(cur.consoleLog, out.PostLogs...)
				cur.consoleLog = append(cur.consoleLog, out.TestLogs...)
				cur.assertions = append(cur.assertions, out.Tests...)
				if len(out.SetVars) > 0 {
					keys := make([]string, 0, len(out.SetVars))
					for k := range out.SetVars {
						keys = append(keys, k)
					}
					sort.Strings(keys)
					for _, k := range keys {
						found := false
						for i := range cur.req.VarsPostResponse {
							if cur.req.VarsPostResponse[i].Key == k {
								cur.req.VarsPostResponse[i].Value = out.SetVars[k]
								cur.req.VarsPostResponse[i].Enabled = true
								found = true
								break
							}
						}
						if !found {
							cur.req.VarsPostResponse = append(cur.req.VarsPostResponse, apiclient.KV{Key: k, Value: out.SetVars[k], Enabled: true})
						}
					}
				}
				// Script vars.unset removes post-response vars and local copies.
				deletedPostVars := map[string]bool{}
				for _, k := range out.DeletedVars {
					deletedPostVars[k] = true
					delete(s.api.localVars, k)
				}
				if len(deletedPostVars) > 0 {
					keptPost := cur.req.VarsPostResponse[:0]
					for _, kv := range cur.req.VarsPostResponse {
						if !deletedPostVars[kv.Key] {
							keptPost = append(keptPost, kv)
						}
					}
					cur.req.VarsPostResponse = keptPost
				}
				// Capture post-response vars into Local scope.
				for _, kv := range reqSnap.VarsPostResponse {
					if kv.Enabled && !deletedPostVars[kv.Key] {
						s.api.localVars[kv.Key] = apiclient.ResolveResponseTemplate(kv.Value, resp)
					}
				}
				s.saveAPILocal()
			}
			entry := apiclient.HistoryEntry{
				At: time.Now(), Method: reqSnap.Method, URL: mergedURL(&reqSnap),
				Request: &reqSnap,
			}
			if resp != nil {
				entry.StatusCode = resp.StatusCode
				entry.Status = resp.Status
				entry.DurationMs = resp.Elapsed.Milliseconds()
			}
			if err != nil {
				entry.Error = err.Error()
			}
			s.api.history = apiclient.AppendHistory(root, entry)
		})
		if w != nil {
			w.Refresh()
		}
	}
	run := func() (*apiclient.Response, apiclient.ScriptOutcome, error) {
		var out apiclient.ScriptOutcome
		vars := baseVars
		sender := func(sctx context.Context, r *apiclient.Request, scriptVars map[string]string) (*apiclient.Response, error) {
			snap := make(map[string]string, len(scriptVars))
			for k, v := range scriptVars {
				snap[k] = v
			}
			sc := make(apiclient.Scopes, 0, len(scopes)+1)
			sc = append(sc, scopes...)
			sc = append(sc, snap)
			return apiclient.Execute(sctx, r, nil, sc, apiclient.ExecuteOptions{Jar: jar, InsecureVerify: reqSnap.InsecureVerify})
		}
		execReq := merged
		preScripts := make([]string, 0, len(st.chainScripts)+1)
		for _, cs := range st.chainScripts {
			preScripts = append(preScripts, cs.PreRequest)
		}
		preScripts = append(preScripts, reqSnap.ScriptPreRequest)
		for _, s := range preScripts {
			if strings.TrimSpace(s) == "" {
				continue
			}
			updated, logs, serr := apiclient.RunPreRequestScript(s, vars, &apiclient.ScriptOptions{Request: &execReq, Send: sender})
			out.Logs = append(out.Logs, logs...)
			out.PreLogs = append(out.PreLogs, logs...)
			if serr != nil {
				out.Logs = append(out.Logs, "Pre-request script error: "+serr.Error())
				out.PreLogs = append(out.PreLogs, "Pre-request script error: "+serr.Error())
			}
			vars = updated
			scopes = append(scopes, updated)
		}
		resp, err := apiclient.Execute(ctx, &execReq, authChain, scopes, apiclient.ExecuteOptions{Jar: jar, InsecureVerify: reqSnap.InsecureVerify})
		if err != nil || resp == nil {
			return resp, out, err
		}
		for _, kv := range reqSnap.VarsPostResponse {
			if kv.Enabled {
				vars[kv.Key] = kv.Value
			}
		}
		opts := &apiclient.ScriptOptions{Request: &execReq, Send: sender}
		postScripts := []string{reqSnap.ScriptPostResponse}
		for i := len(st.chainScripts) - 1; i >= 0; i-- {
			postScripts = append(postScripts, st.chainScripts[i].PostResponse)
		}
		out.SetVars = map[string]string{}
		for _, s := range postScripts {
			if strings.TrimSpace(s) == "" {
				continue
			}
			pout, serr := apiclient.RunPostResponseScript(s, vars, resp, opts)
			out.Logs = append(out.Logs, pout.Logs...)
			out.PostLogs = append(out.PostLogs, pout.Logs...)
			out.Tests = append(out.Tests, pout.Tests...)
			for k, v := range pout.SetVars {
				out.SetVars[k] = v
				vars[k] = v
			}
			out.DeletedVars = append(out.DeletedVars, pout.DeletedVars...)
			for _, k := range pout.DeletedVars {
				delete(vars, k)
			}
			if serr != nil {
				out.Logs = append(out.Logs, "Post-response script error: "+serr.Error())
				out.PostLogs = append(out.PostLogs, "Post-response script error: "+serr.Error())
			}
		}
		testScripts := []string{reqSnap.Tests}
		for i := len(st.chainScripts) - 1; i >= 0; i-- {
			testScripts = append(testScripts, st.chainScripts[i].Tests)
		}
		for _, s := range testScripts {
			if strings.TrimSpace(s) == "" {
				continue
			}
			tests, logs, serr := apiclient.RunTestScript(s, vars, resp, opts)
			out.Tests = append(out.Tests, tests...)
			out.Logs = append(out.Logs, logs...)
			out.TestLogs = append(out.TestLogs, logs...)
			if serr != nil {
				out.Logs = append(out.Logs, "Tests script error: "+serr.Error())
				out.TestLogs = append(out.TestLogs, "Tests script error: "+serr.Error())
				if len(tests) == 0 {
					failed := false
					out.Tests = append(out.Tests, apiclient.Assertion{Kind: "script", Value: "(tests script)", Passed: &failed, Detail: serr.Error()})
				}
			}
		}
		return resp, out, nil
	}
	if dispatch == nil {
		resp, out, err := run()
		finish(resp, err, out)
		return
	}
	go func() {
		resp, out, err := run()
		dispatch(func() {
			defer func() { _ = recover() }()
			finish(resp, err, out)
		})
	}()
}

func mergedURL(req *apiclient.Request) string { return req.URL }

// --- runner ---

func (ws *Workspace) runAPICollection(update updateFn, w *gpui.Window) {
	c := ws.api.collection
	if c == nil || ws.api.running != "" {
		return
	}
	reqs := apiclient.CollectRequests(c.Items)
	if len(reqs) == 0 {
		ws.api.status = "Collection is empty"
		return
	}
	ws.ensureAPIState()
	scopes := ws.apiScopes(nil)
	local := map[string]string{}
	for k, v := range ws.api.localVars {
		local[k] = v
	}
	ws.api.running = fmt.Sprintf("Running %d requests…", len(reqs))
	authChain := []*apiclient.Auth{}
	if c.Auth != nil {
		authChain = append(authChain, c.Auth)
	}
	dispatch := ws.dispatch
	progress := func(p apiclient.RunProgress) {
		msg := fmt.Sprintf("Run: %d/%d passed %d failed %d", p.Index+1, p.Total, p.Passed, p.Failed)
		if p.Done {
			msg = fmt.Sprintf("Run complete: %d passed, %d failed", p.Passed, p.Failed)
		}
		if dispatch == nil {
			ws.api.status = msg
			if p.Done {
				ws.api.running = ""
				for k, v := range local {
					ws.api.localVars[k] = v
				}
				ws.saveAPILocal()
			}
			return
		}
		dispatch(func() {
			defer func() { _ = recover() }()
			update(func(s *Workspace) {
				s.api.status = msg
				if p.Done {
					s.api.running = ""
					for k, v := range local {
						s.api.localVars[k] = v
					}
					s.saveAPILocal()
				}
			})
			if w != nil {
				w.Refresh()
			}
		})
	}
	if dispatch == nil {
		apiclient.RunRequests(context.Background(), reqs, authChain, scopes, local, c.Scripts, progress)
		return
	}
	go apiclient.RunRequests(context.Background(), reqs, authChain, scopes, local, c.Scripts, progress)
}

// saveCollectionToDisk writes an imported collection tree to root.
func saveCollectionToDisk(c *apiclient.Collection, root string) error {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	if err := apiclient.SaveInheritanceFile(root, "collection.api", c.Headers, c.Auth, c.Vars, c.Scripts); err != nil {
		return err
	}
	for _, env := range c.Environments {
		if err := apiclient.SaveEnvironment(filepath.Join(root, "environments"), c.Name, env, nil); err != nil {
			return err
		}
	}
	var walk func(items []apiclient.Item, dir string) error
	walk = func(items []apiclient.Item, dir string) error {
		seq := 1
		for _, it := range items {
			if it.Request != nil {
				if it.Request.Seq == 0 {
					it.Request.Seq = seq
				}
				seq++
				path := apiclient.UniqueRequestPath(dir, it.Request.Name)
				if err := apiclient.SaveRequestFile(it.Request, path); err != nil {
					return err
				}
			} else if it.Folder != nil {
				sub := filepath.Join(dir, it.Folder.Name)
				if err := os.MkdirAll(sub, 0o755); err != nil {
					return err
				}
				if err := apiclient.SaveInheritanceFile(sub, "folder.api", it.Folder.Headers, it.Folder.Auth, it.Folder.Vars, it.Folder.Scripts); err != nil {
					return err
				}
				if err := walk(it.Folder.Items, sub); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(c.Items, root)
}
