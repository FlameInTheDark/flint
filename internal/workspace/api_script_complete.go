package workspace

import (
	"sort"
	"strings"

	"github.com/FlameInTheDark/flint/internal/editor"
	"github.com/FlameInTheDark/flint/internal/lsp"
)

// API script editor completions.
//
// The pre/post/tests script panes hold in-memory JS buffers (no file
// path), so no external language server ever attaches to them — and a
// stock TS server would not know Flint's own script API (vars/request/
// response/expect/…) anyway. These completions are therefore built in:
// a small context-aware provider over the buffer text, feeding the same
// completion popup and accept path as LSP items. Member completion after
// vars./response./expect(...).to.be. etc., global suggestions and
// snippets at statement position, and variable-name completion inside
// vars.get("…")-style calls. The catalog mirrors the runtime prelude
// in internal/apiclient/js.go — keep the two in sync.

// isAPIScriptBuffer reports whether b is one of the API client's embedded
// JS script editors. Those are the only buffers with a javascript
// LangOverride and no file path (real .js files carry a path).
func (ws *Workspace) isAPIScriptBuffer(b *editor.Buffer) bool {
	return b != nil && b.Path == "" && b.Kind == editor.KindText && b.LangOverride == "javascript"
}

// apiScriptVarNames collects the variable names script completions offer
// inside vars.get("…")-style calls: environment, collection and local
// (post-response saved) scopes.
func (ws *Workspace) apiScriptVarNames() []string {
	seen := map[string]bool{}
	var out []string
	add := func(n string) {
		if n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	if env := ws.selectedAPIEnv(); env != nil {
		for _, n := range env.SortedNames() {
			add(n)
		}
	}
	if c := ws.api.collection; c != nil {
		for _, kv := range c.Vars {
			add(kv.Key)
		}
	}
	for n := range ws.api.localVars {
		add(n)
	}
	sort.Strings(out)
	return out
}

// showAPIScriptCompletions recomputes the popup items for a script buffer
// at its current cursor and installs them (or clears the popup).
func (ws *Workspace) showAPIScriptCompletions(b *editor.Buffer) {
	ws.completion = nil
	items := apiScriptCompletions(b.Text(), b.Cursor, ws.apiScriptVarNames())
	if len(items) > 0 {
		ws.completion = &completionState{buffer: b, revision: b.Revision, cursor: b.Cursor, items: items}
	}
}

type scriptCompItem struct {
	label, insert, detail string
	kind                  int
}

func (s scriptCompItem) lspItem() lsp.CompletionItem {
	ins := s.insert
	if ins == "" {
		ins = s.label
	}
	return lsp.CompletionItem{Label: s.label, Detail: s.detail, Kind: s.kind, InsertText: ins, InsertTextFormat: 1}
}

func scriptCompItems(list []scriptCompItem) []lsp.CompletionItem {
	out := make([]lsp.CompletionItem, 0, len(list))
	for _, it := range list {
		out = append(out, it.lspItem())
	}
	return out
}

// filterScriptItems keeps items whose label starts with prefix
// (case-insensitive), de-duplicated by label, catalog order preserved.
func filterScriptItems(items []lsp.CompletionItem, prefix string) []lsp.CompletionItem {
	lower := strings.ToLower(prefix)
	seen := map[string]bool{}
	out := items[:0]
	for _, it := range items {
		if lower != "" && !strings.HasPrefix(strings.ToLower(it.Label), lower) {
			continue
		}
		if seen[it.Label] {
			continue
		}
		seen[it.Label] = true
		out = append(out, it)
	}
	return out
}

// apiScriptCompletions computes Flint script completions for text at byte
// offset. Contexts: member completion after a dot (vars./response./
// request./expect-chains/crypto/console/assert/…), variable names inside
// vars.get("…") string literals, and globals+snippets+keywords at
// statement position. Results are pre-filtered by the typed prefix.
func apiScriptCompletions(text string, offset int, varNames []string) []lsp.CompletionItem {
	if offset < 0 {
		offset = 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	head := text[:offset]
	start := offset
	for start > 0 {
		c := head[start-1]
		if c == '_' || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9') {
			start--
		} else {
			break
		}
	}
	prefix := head[start:offset]
	before := head[:start]

	if items, ok := scriptVarNameCompletions(before, prefix, varNames); ok {
		return items
	}
	if strings.HasSuffix(before, ".") {
		return filterScriptItems(scriptMemberCompletions(before), prefix)
	}
	return filterScriptItems(scriptGlobalItems(), prefix)
}

// scriptVarNameCompletions handles the string-literal context of
// vars.get("…") / env.set("…", …) / processEnv("…"): it returns the
// known variable names. The second result reports whether the cursor is
// in such a literal at all.
func scriptVarNameCompletions(before, prefix string, varNames []string) ([]lsp.CompletionItem, bool) {
	trimmed := strings.TrimRight(before, " \t")
	if trimmed == "" {
		return nil, false
	}
	last := trimmed[len(trimmed)-1]
	if last != '\'' && last != '"' {
		return nil, false
	}
	inner := strings.TrimRight(trimmed[:len(trimmed)-1], " \t")
	if !strings.HasSuffix(inner, "(") {
		return nil, false
	}
	inner = strings.TrimRight(inner[:len(inner)-1], " \t")
	w := len(inner)
	for w > 0 {
		c := inner[w-1]
		if c == '_' || c == '$' || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9') {
			w--
		} else {
			break
		}
	}
	switch inner[w:] {
	case "get", "set", "has", "unset", "remove", "processEnv":
	default:
		return nil, false
	}
	lower := strings.ToLower(prefix)
	var out []lsp.CompletionItem
	for _, n := range varNames {
		if lower == "" || strings.HasPrefix(strings.ToLower(n), lower) {
			out = append(out, lsp.CompletionItem{Label: n, Detail: "variable", Kind: 6, InsertText: n, InsertTextFormat: 1})
		}
	}
	return out, true
}

// matchingParen returns the index of the ')' matching the '(' just before
// s[0:], scanning strings crudely (quotes with backslash escapes). -1 if
// unbalanced.
func matchingParen(s string) int {
	depth := 1
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"', '`':
			quote = c
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// scriptMemberCompletions resolves completions after a trailing dot;
// before includes that dot and excludes the word being typed.
func scriptMemberCompletions(before string) []lsp.CompletionItem {
	chain := before[:len(before)-1] // drop trailing dot

	// expect(...) chains: .to. / .to.be. / .to.have. / .to.deep.
	if idx := strings.LastIndex(chain, "expect("); idx >= 0 {
		rest := chain[idx+len("expect("): ]
		if closeIdx := matchingParen(rest); closeIdx >= 0 {
			after := rest[closeIdx+1:]
			if !strings.Contains(after, "(") {
				segs := splitChainSegments(after)
				return scriptCompItems(expectItemsFor(segs))
			}
			return nil // after a completed assertion call: nothing to chain
		}
		return nil // cursor inside expect( … ) arguments
	}

	// sendRequest(...) result members (status is a property here, unlike
	// response.status()).
	if idx := strings.LastIndex(chain, "sendRequest("); idx >= 0 {
		rest := chain[idx+len("sendRequest("): ]
		if closeIdx := matchingParen(rest); closeIdx == len(rest)-1 {
			return scriptCompItems(sendResultItems)
		}
	}

	trimmed := strings.TrimRight(chain, " \t")
	if isStringReturningCall(trimmed) {
		return scriptCompItems(stringProtoItems)
	}
	if isArrayReturningCall(trimmed) {
		return scriptCompItems(arrayProtoItems)
	}
	if strings.Contains(trimmed, "new Date(") && strings.HasSuffix(trimmed, ")") {
		return scriptCompItems(dateInstanceItems)
	}

	// Plain dotted chain: scan back over word chars and dots.
	i := len(chain)
	for i > 0 {
		c := chain[i-1]
		if c == '.' || c == '_' || c == '$' || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9') {
			i--
		} else {
			break
		}
	}
	segs := splitChainSegments(chain[i:])
	if len(segs) == 0 {
		return nil
	}
	switch segs[0] {
	case "vars", "env", "variables":
		if len(segs) == 1 {
			return scriptCompItems(varItems)
		}
	case "request":
		if len(segs) == 1 {
			return scriptCompItems(requestItems)
		}
	case "response":
		if len(segs) == 1 {
			return scriptCompItems(responseItems)
		}
	case "crypto":
		if len(segs) == 1 {
			return scriptCompItems(cryptoItems)
		}
	case "CryptoJS":
		switch {
		case len(segs) == 1:
			return scriptCompItems(cryptoJSItems)
		case len(segs) == 2 && segs[1] == "AES":
			return scriptCompItems(cryptoAESItems)
		case len(segs) == 2 && segs[1] == "enc":
			return scriptCompItems(cryptoEncItems)
		case len(segs) == 3 && segs[1] == "enc":
			return scriptCompItems(cryptoEncPartItems)
		}
	case "console":
		if len(segs) == 1 {
			return scriptCompItems(consoleItems)
		}
	case "assert":
		if len(segs) == 1 {
			return scriptCompItems(assertItems)
		}
	case "JSON":
		if len(segs) == 1 {
			return scriptCompItems(jsonItems)
		}
	case "Math":
		if len(segs) == 1 {
			return scriptCompItems(mathItems)
		}
	case "Object":
		if len(segs) == 1 {
			return scriptCompItems(objectItems)
		}
	case "Array":
		if len(segs) == 1 {
			return scriptCompItems(arrayCtorItems)
		}
	case "String":
		if len(segs) == 1 {
			return scriptCompItems(stringCtorItems)
		}
	case "Number":
		if len(segs) == 1 {
			return scriptCompItems(numberItems)
		}
	case "Date":
		if len(segs) == 1 {
			return scriptCompItems(dateCtorItems)
		}
	case "Promise":
		if len(segs) == 1 {
			return scriptCompItems(promiseItems)
		}
	}
	return nil
}

func splitChainSegments(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ".") {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// expectItemsFor maps the .to.… chain segments after expect(...) to the
// assertion catalog for that position.
func expectItemsFor(segs []string) []scriptCompItem {
	if len(segs) == 0 {
		return expectDirectItems
	}
	switch segs[len(segs)-1] {
	case "be":
		return expectBeItems
	case "have":
		return expectHaveItems
	case "deep":
		return []scriptCompItem{{"equal", "equal(", "deep-equal assertion", 2}}
	case "all", "any":
		if len(segs) >= 2 && segs[len(segs)-2] == "have" {
			return []scriptCompItem{{"keys", "keys(", "exact key set assertion", 2}}
		}
	case "to", "not":
		return expectDirectItems
	}
	return nil
}

func m(label, detail string) scriptCompItem {
	return scriptCompItem{label: label, insert: label + "(", detail: detail, kind: 2}
}

func prop(label, detail string) scriptCompItem {
	return scriptCompItem{label: label, insert: label, detail: detail, kind: 10}
}

var varItems = []scriptCompItem{
	m("get", "vars.get(name) → value"),
	m("set", "vars.set(name, value) — pre-request feeds {{name}}; post-response saves"),
	m("has", "vars.has(name) → boolean"),
	m("unset", "vars.unset(name) — remove a saved variable"),
	m("remove", "vars.remove(name) — alias of unset"),
	m("all", "vars.all() → object of all variables"),
	m("toObject", "vars.toObject() → object of all variables"),
}

var requestItems = []scriptCompItem{
	m("method", "request.method() → HTTP method"),
	m("url", "request.url() → URL"),
	m("setMethod", "request.setMethod(m) — mutate the outgoing request"),
	m("setUrl", "request.setUrl(u) — mutate the outgoing request"),
	m("setURL", "request.setURL(u) — alias of setUrl"),
	m("header", "request.header(name) → header value"),
	m("setHeader", "request.setHeader(name, value)"),
	m("addHeader", "request.addHeader(name, value)"),
	m("removeHeader", "request.removeHeader(name)"),
	m("headers", "request.headers() → [{key, value}]"),
	m("body", "request.body() → request body text"),
	m("setBody", "request.setBody(body) — objects are JSON-stringified"),
	m("json", "request.json() → parsed request body"),
	m("toObject", "request.toObject() → {method, url, headers, body}"),
}

var responseItems = []scriptCompItem{
	m("status", "response.status() → HTTP status code"),
	m("code", "response.code() → alias of status()"),
	m("bodyText", "response.bodyText() → raw body text"),
	m("text", "response.text() → alias of bodyText()"),
	m("body", "response.body() → parsed JSON or raw text"),
	m("json", "response.json() → parsed JSON body"),
	m("header", "response.header(name) → header value"),
	m("headers", "response.headers() → [{key, value}]"),
	m("headersObject", "response.headersObject() → {name: value}"),
	m("timeMs", "response.timeMs() → duration in ms"),
	m("ok", "response.ok() → true for 2xx"),
}

var sendResultItems = []scriptCompItem{
	prop("status", "HTTP status code"),
	prop("code", "alias of status"),
	prop("statusText", "HTTP status text"),
	prop("headers", "[{key, value}]"),
	m("header", "header(name) → header value"),
	prop("body", "parsed JSON body or raw text"),
	prop("bodyText", "raw body text"),
	prop("text", "alias of bodyText"),
	prop("json", "parsed JSON body"),
	prop("timeMs", "duration in ms"),
}

var cryptoItems = []scriptCompItem{
	m("md5", "crypto.md5(text) → hex digest"),
	m("sha1", "crypto.sha1(text) → hex digest"),
	m("sha256", "crypto.sha256(text) → hex digest"),
	m("sha512", "crypto.sha512(text) → hex digest"),
	m("hmacSha256", "crypto.hmacSha256(key, text) → hex"),
	m("hmacSha1", "crypto.hmacSha1(key, text) → hex"),
	m("hmacMd5", "crypto.hmacMd5(key, text) → hex"),
	m("hmacSha512", "crypto.hmacSha512(key, text) → hex"),
	m("base64Encode", "crypto.base64Encode(text)"),
	m("base64Decode", "crypto.base64Decode(text)"),
	m("hexEncode", "crypto.hexEncode(text)"),
	m("hexDecode", "crypto.hexDecode(text)"),
}

var cryptoJSItems = []scriptCompItem{
	m("MD5", "CryptoJS.MD5(message) → word string"),
	m("SHA1", "CryptoJS.SHA1(message) → word string"),
	m("SHA256", "CryptoJS.SHA256(message) → word string"),
	m("SHA512", "CryptoJS.SHA512(message) → word string"),
	m("HMAC", "CryptoJS.HMAC(message, key, algo) → word string"),
	prop("AES", "CryptoJS.AES.encrypt/decrypt (passphrase)"),
	prop("enc", "CryptoJS.enc.Hex/Utf8/Base64"),
}

var cryptoAESItems = []scriptCompItem{
	m("encrypt", "CryptoJS.AES.encrypt(text, passphrase)"),
	m("decrypt", "CryptoJS.AES.decrypt(cipher, passphrase)"),
}

var cryptoEncItems = []scriptCompItem{
	prop("Hex", "CryptoJS.enc.Hex — hex codec"),
	prop("Utf8", "CryptoJS.enc.Utf8 — utf8 codec"),
	prop("Base64", "CryptoJS.enc.Base64 — base64 codec"),
}

var cryptoEncPartItems = []scriptCompItem{
	m("parse", "parse(value) → word string"),
	m("stringify", "stringify(word) → string"),
}

var consoleItems = []scriptCompItem{
	m("log", "console.log(…) → script output"),
	m("info", "console.info(…)"),
	m("debug", "console.debug(…)"),
	m("warn", "console.warn(…)"),
	m("error", "console.error(…)"),
	m("clear", "console.clear() — empty the script output"),
}

var assertItems = []scriptCompItem{
	m("ok", "assert.ok(value, msg) — truthy check"),
	m("equal", "assert.equal(a, b, msg) — deep equal"),
	m("deepEqual", "assert.deepEqual(a, b, msg)"),
	m("strictEqual", "assert.strictEqual(a, b, msg) ==="),
	m("notEqual", "assert.notEqual(a, b, msg)"),
	m("notStrictEqual", "assert.notStrictEqual(a, b, msg)"),
	m("match", "assert.match(str, pattern, msg)"),
	m("throws", "assert.throws(fn, msg)"),
	m("fail", "assert.fail(msg) — always throws"),
}

var expectDirectItems = []scriptCompItem{
	prop("to", "chain word (no-op)"),
	prop("not", "negate the assertion"),
	prop("have", "have assertions: status/header/body/…"),
	prop("be", "be assertions: success/error/true/ok/…"),
	m("equal", "deep-equal assertion"),
	m("eql", "alias of equal"),
	prop("deep", "deep.equal"),
	m("include", "string/array/object containment"),
	m("includes", "alias of include"),
	m("contain", "alias of include"),
	m("contains", "alias of include"),
	m("above", "number > n"),
	m("below", "number < n"),
	m("least", "number >= n"),
	m("most", "number <= n"),
	m("greaterThan", "alias of above"),
	m("gt", "alias of above"),
	m("lessThan", "alias of below"),
	m("lt", "alias of below"),
	m("gte", "alias of least"),
	m("lte", "alias of most"),
	m("match", "string matches pattern"),
	m("length", "length equals n"),
	m("lengthOf", "alias of length"),
	m("property", "has property (optionally equal value)"),
	m("member", "array contains member"),
	m("members", "array contains all members"),
	m("keys", "exact key set"),
	m("oneOf", "value is one of arr"),
	m("closeTo", "number within delta"),
	m("string", "string containing substring"),
	m("respondTo", "responds to method name"),
}

var expectBeItems = []scriptCompItem{
	prop("true", "is exactly true"),
	prop("false", "is exactly false"),
	prop("null", "is null"),
	prop("undefined", "is undefined"),
	prop("exist", "not null/undefined"),
	prop("ok", "truthy"),
	prop("empty", "empty string/array/object"),
	prop("success", "response is 2xx"),
	prop("error", "response is 4xx/5xx"),
	m("a", "type check: .to.be.a('string')"),
	m("an", "alias of a"),
	m("instanceOf", "instanceof check"),
	m("equal", "deep-equal assertion"),
	m("eql", "alias of equal"),
	m("above", "number > n"),
	m("below", "number < n"),
	m("least", "number >= n"),
	m("most", "number <= n"),
	m("gt", "alias of above"),
	m("lt", "alias of below"),
	m("gte", "alias of least"),
	m("lte", "alias of most"),
	m("greaterThan", "alias of above"),
	m("lessThan", "alias of below"),
	m("includes", "containment assertion"),
	m("contains", "alias of includes"),
	m("include", "alias of includes"),
	m("member", "array contains member"),
	m("members", "array contains all members"),
	m("keys", "exact key set"),
	m("lengthOf", "length equals n"),
	m("length", "alias of lengthOf"),
	m("property", "has property assertion"),
	m("oneOf", "value is one of arr"),
	m("closeTo", "number within delta"),
	m("string", "string containing substring"),
	m("respondTo", "responds to method name"),
	m("match", "string matches pattern"),
}

var expectHaveItems = []scriptCompItem{
	m("status", "response status equals code"),
	m("header", "response has header (optionally equal value)"),
	m("body", "response body includes / deep-equals"),
	m("jsonBodyMember", "response JSON path exists (optionally equal)"),
	m("length", "length equals n"),
	m("lengthOf", "alias of length"),
	m("property", "has property assertion"),
	m("member", "array contains member"),
	m("members", "array contains all members"),
	m("keys", "exact key set"),
	prop("all", "all.keys — exact key set"),
	prop("any", "any.keys — exact key set"),
}

// isStringReturningCall reports whether a chain ending at a dot is a call
// (or chain suffix) known to produce a string in Flint scripts, so String
// prototype members apply. Heuristic by suffix — no type inference.
func isStringReturningCall(chain string) bool {
	for _, suf := range []string{
		".bodyText()", ".text()", ".method()", ".url()", ".toString()",
		".toUpperCase()", ".toLowerCase()", ".trim()", "request.body()",
	} {
		if strings.HasSuffix(chain, suf) {
			return true
		}
	}
	if !strings.HasSuffix(chain, ")") {
		return false
	}
	for _, mid := range []string{
		"vars.get(", "env.get(", "variables.get(", "processEnv(",
		"btoa(", "atob(", "String(", ".header(", ".join(",
		"crypto.md5(", "crypto.sha1(", "crypto.sha256(", "crypto.sha512(",
		"crypto.hmac", "crypto.base64Encode(", "crypto.base64Decode(",
		"crypto.hexEncode(", "crypto.hexDecode(",
	} {
		if strings.Contains(chain, mid) {
			return true
		}
	}
	return false
}

// isArrayReturningCall reports whether a chain ending at a dot ends in a
// .split()/.map()/.filter() call, so Array prototype members apply.
func isArrayReturningCall(chain string) bool {
	if !strings.HasSuffix(chain, ")") {
		return false
	}
	for _, mid := range []string{".split(", ".map(", ".filter("} {
		if strings.Contains(chain, mid) {
			return true
		}
	}
	return false
}

var jsonItems = []scriptCompItem{
	m("stringify", "JSON.stringify(value)"),
	m("parse", "JSON.parse(text)"),
}

var mathItems = []scriptCompItem{
	m("floor", "Math.floor(x)"),
	m("ceil", "Math.ceil(x)"),
	m("round", "Math.round(x)"),
	m("trunc", "Math.trunc(x)"),
	m("abs", "Math.abs(x)"),
	m("max", "Math.max(...values)"),
	m("min", "Math.min(...values)"),
	m("pow", "Math.pow(base, exp)"),
	m("sqrt", "Math.sqrt(x)"),
	m("sin", "Math.sin(x)"),
	m("cos", "Math.cos(x)"),
	m("log", "Math.log(x)"),
	m("exp", "Math.exp(x)"),
	m("random", "Math.random() → [0, 1)"),
	m("sign", "Math.sign(x)"),
	prop("PI", "Math.PI"),
	prop("E", "Math.E"),
}

var objectItems = []scriptCompItem{
	m("keys", "Object.keys(obj)"),
	m("values", "Object.values(obj)"),
	m("entries", "Object.entries(obj)"),
	m("assign", "Object.assign(target, ...sources)"),
	m("freeze", "Object.freeze(obj)"),
	m("is", "Object.is(a, b)"),
}

var arrayCtorItems = []scriptCompItem{
	m("isArray", "Array.isArray(v)"),
	m("from", "Array.from(iterable)"),
	m("of", "Array.of(...items)"),
}

var stringCtorItems = []scriptCompItem{
	m("fromCharCode", "String.fromCharCode(...codes)"),
}

var numberItems = []scriptCompItem{
	m("isInteger", "Number.isInteger(n)"),
	m("isNaN", "Number.isNaN(n)"),
	m("isFinite", "Number.isFinite(n)"),
	m("parseInt", "Number.parseInt(s)"),
	m("parseFloat", "Number.parseFloat(s)"),
}

var dateCtorItems = []scriptCompItem{
	m("now", "Date.now() → epoch ms"),
	m("parse", "Date.parse(s) → epoch ms"),
	m("UTC", "Date.UTC(y, m, d, …) → epoch ms"),
}

var promiseItems = []scriptCompItem{
	m("resolve", "Promise.resolve(v)"),
	m("reject", "Promise.reject(e)"),
	m("all", "Promise.all(iterable)"),
	m("race", "Promise.race(iterable)"),
	m("allSettled", "Promise.allSettled(iterable)"),
}

var stringProtoItems = []scriptCompItem{
	prop("length", "string length"),
	m("toUpperCase", "toUpperCase()"),
	m("toLowerCase", "toLowerCase()"),
	m("trim", "trim()"),
	m("trimStart", "trimStart()"),
	m("trimEnd", "trimEnd()"),
	m("slice", "slice(start, end)"),
	m("substring", "substring(start, end)"),
	m("includes", "includes(sub)"),
	m("indexOf", "indexOf(sub)"),
	m("lastIndexOf", "lastIndexOf(sub)"),
	m("charAt", "charAt(i)"),
	m("charCodeAt", "charCodeAt(i)"),
	m("split", "split(sep) → array"),
	m("replace", "replace(from, to)"),
	m("replaceAll", "replaceAll(from, to)"),
	m("startsWith", "startsWith(prefix)"),
	m("endsWith", "endsWith(suffix)"),
	m("repeat", "repeat(n)"),
	m("padStart", "padStart(len, fill)"),
	m("padEnd", "padEnd(len, fill)"),
	m("concat", "concat(other)"),
	m("toString", "toString()"),
}

var arrayProtoItems = []scriptCompItem{
	prop("length", "array length"),
	m("push", "push(...items)"),
	m("pop", "pop()"),
	m("shift", "shift()"),
	m("unshift", "unshift(...items)"),
	m("splice", "splice(start, deleteCount)"),
	m("slice", "slice(start, end)"),
	m("indexOf", "indexOf(v)"),
	m("includes", "includes(v)"),
	m("join", "join(sep) → string"),
	m("map", "map(fn)"),
	m("filter", "filter(fn)"),
	m("find", "find(fn)"),
	m("findIndex", "findIndex(fn)"),
	m("forEach", "forEach(fn)"),
	m("reduce", "reduce(fn, init)"),
	m("some", "some(fn)"),
	m("every", "every(fn)"),
	m("concat", "concat(other)"),
	m("toString", "toString()"),
}

var dateInstanceItems = []scriptCompItem{
	m("getTime", "getTime() → epoch ms"),
	m("toISOString", "toISOString()"),
	m("getFullYear", "getFullYear()"),
	m("getMonth", "getMonth() (0-11)"),
	m("getDate", "getDate()"),
	m("getDay", "getDay() (0-6)"),
	m("getHours", "getHours()"),
	m("getMinutes", "getMinutes()"),
	m("getSeconds", "getSeconds()"),
	m("toString", "toString()"),
	m("toDateString", "toDateString()"),
}

func scriptGlobalItems() []lsp.CompletionItem {
	items := []scriptCompItem{
		{label: "test", insert: "test('', () => {\n\t\n})", detail: "test(name, fn) — register a named test", kind: 3},
		{label: "check", insert: "check('', () => {\n\t\n})", detail: "check(name, fn) — alias of test", kind: 3},
		{label: "expect", insert: "expect(", detail: "expect(actual) — chai-style assertions", kind: 3},
		{label: "assert", insert: "assert(", detail: "assert(cond, msg) — also assert.equal/ok/…", kind: 3},
		{label: "vars", insert: "vars", detail: "vars.get/set/has/unset/all — variable store", kind: 6},
		{label: "variables", insert: "variables", detail: "alias of vars", kind: 6},
		{label: "env", insert: "env", detail: "alias of vars", kind: 6},
		{label: "processEnv", insert: "processEnv(", detail: "processEnv(name) → OS environment value", kind: 3},
		{label: "request", insert: "request", detail: "request — outgoing request (pre-request scripts)", kind: 6},
		{label: "response", insert: "response", detail: "response — incoming response (post-response/tests)", kind: 6},
		{label: "sendRequest", insert: "sendRequest({\n\tmethod: 'GET',\n\turl: ''\n})", detail: "sendRequest(spec) — synchronously call another endpoint", kind: 3},
		{label: "console", insert: "console", detail: "console.log/warn/error/info/debug/clear", kind: 6},
		{label: "crypto", insert: "crypto", detail: "crypto — md5/sha256/hmac/base64 helpers", kind: 6},
		{label: "CryptoJS", insert: "CryptoJS", detail: "CryptoJS — MD5/SHA256/HMAC/AES/enc", kind: 6},
		{label: "xml2Json", insert: "xml2Json(", detail: "xml2Json(xml) → parsed object", kind: 3},
		{label: "parseXml", insert: "parseXml(", detail: "alias of xml2Json", kind: 3},
		{label: "btoa", insert: "btoa(", detail: "base64-encode string", kind: 3},
		{label: "atob", insert: "atob(", detail: "base64-decode string", kind: 3},
		{label: "setTimeout", insert: "setTimeout(() => {\n\t\n}, 0)", detail: "setTimeout(fn, ms) — runs fn immediately in Flint scripts", kind: 3},
		{label: "clearTimeout", insert: "clearTimeout(", detail: "no-op in Flint scripts", kind: 3},
		{label: "JSON", insert: "JSON", detail: "JSON.stringify/parse", kind: 9},
		{label: "Math", insert: "Math", detail: "Math.*", kind: 9},
		{label: "Object", insert: "Object", detail: "Object.keys/values/entries/assign", kind: 3},
		{label: "Array", insert: "Array", detail: "Array.isArray/from", kind: 7},
		{label: "String", insert: "String", detail: "String(value)", kind: 7},
		{label: "Number", insert: "Number", detail: "Number(value)", kind: 7},
		{label: "Boolean", insert: "Boolean", detail: "Boolean(value)", kind: 7},
		{label: "parseInt", insert: "parseInt(", detail: "parseInt(string, radix)", kind: 3},
		{label: "parseFloat", insert: "parseFloat(", detail: "parseFloat(string)", kind: 3},
	}
	for _, kw := range []string{"const", "let", "var", "function", "return", "if", "else", "for", "while", "try", "catch", "throw", "new", "typeof", "await", "async", "of", "in", "true", "false", "null", "undefined", "this"} {
		items = append(items, scriptCompItem{label: kw, insert: kw, detail: "keyword", kind: 14})
	}
	items = append(items,
		scriptCompItem{label: "test block", insert: "test('', () => {\n\t\n});", detail: "Snippet — named test", kind: 15},
		scriptCompItem{label: "expect status", insert: "expect(response.status()).to.equal(200);", detail: "Snippet — assert HTTP 200", kind: 15},
		scriptCompItem{label: "expect json member", insert: "expect(response).to.have.jsonBodyMember('');", detail: "Snippet — assert a JSON path exists", kind: 15},
		scriptCompItem{label: "set var", insert: "vars.set('', '');", detail: "Snippet — vars.set(name, value)", kind: 15},
		scriptCompItem{label: "send request", insert: "const res = sendRequest({\n\tmethod: 'GET',\n\turl: ''\n});", detail: "Snippet — call another endpoint", kind: 15},
		scriptCompItem{label: "log body", insert: "console.log(response.bodyText());", detail: "Snippet — log the response body", kind: 15},
	)
	return scriptCompItems(items)
}
