# Flint API Client — Scripting & Testing Guide

Flint requests carry three JavaScript slots — **pre-request**, **post-response**, and **tests** — executed by an embedded ES2026 engine (ekuma, pure Go) around every send. This guide documents the complete script API, execution order, variable model, assertion library, and migration notes for Postman/Bruno users.

Scripts use Flint's own names (`vars`, `request`, `response`, `sendRequest`, `expect`, `test`), with capability parity to Postman/Bruno. There are deliberately no `pm.*`/`bru.*` objects — see [Migrating existing scripts](#migrating-postman--bruno-scripts).

## Contents

- [Execution model](#execution-model)
- [Where scripts live](#where-scripts-live)
- [Variables](#variables)
- [The `request` object (pre-request mutation)](#the-request-object-pre-request-mutation)
- [`sendRequest`](#sendrequest)
- [The `response` object](#the-response-object)
- [Console](#console)
- [Testing: `test()` and `check()`](#testing-test-and-check)
- [`expect()` reference](#expect-reference)
- [`assert()` reference](#assert-reference)
- [Crypto helpers](#crypto-helpers)
- [XML helpers](#xml-helpers)
- [Worked examples](#worked-examples)
- [Collection runner behaviour](#collection-runner-behaviour)
- [Migrating Postman / Bruno scripts](#migrating-postman--bruno-scripts)
- [Limits & security notes](#limits--security-notes)
- [Troubleshooting](#troubleshooting)

## Execution model

For a single **Send**, the pipeline is:

1. Build the effective request: collection/folder headers are prepended to the request's own headers; variable scopes are merged (see [Variables](#variables)).
2. **Pre-request scripts** run — inherited (collection → folder) first, then the request's own. They see `vars`, `request` (mutable), `sendRequest`, `console`, `processEnv`, and the crypto/XML helpers. `vars.set` values feed `{{template}}` expansion for this send; `request.*` mutations apply to the outgoing request.
3. The HTTP call executes (auth resolution, template expansion, redirects/cookies per request settings).
4. Declarative **post-response vars** (`vars:post-response` templates such as `{{res.body.token}}`) are captured into the Local scope.
5. **Post-response scripts** run — the request's own first, then inherited (folder → collection). `vars.set` persists as post-response vars; `vars.unset` removes them.
6. **Tests scripts** run — the request's own first, then inherited (folder → collection) — with the final variable state. `test()` results are appended to the declarative assertion results in the Tests view.

Each script runs in a fresh VM with a **5 second timeout** (infinite loops are cancelled). Script errors never abort the HTTP call: they are appended to the tab console log (`Pre-request script error: …`, etc.). Errors inside `test()` callbacks become failed test assertions instead.

Async functions are supported in tests (`async () => { const r = await … }`); microtasks drain before the script ends. There is no timer event loop — `setTimeout(fn, delay)` runs `fn` **synchronously and immediately** (the delay is ignored) and returns `0`; `clearTimeout` is a no-op. `sendRequest` is synchronous (see below).

## Where scripts live

In a request's `.api` file (the same slots the **Scripts & Tests** tab edits):

```
script:pre-request {
vars.set("route", "users");
request.setHeader("X-Request-Id", crypto.sha256(vars.get("route")).slice(0, 8));
}

script:post-response {
vars.set("token", response.body().token);
}

tests {
test("status is 200", function() {
  expect(response).to.have.status(200);
});
}
```

Collections and folders carry the same three blocks in `collection.api` / `folder.api`. Inherited scripts are currently authored by editing those files directly (there is no collection-level scripts editor UI yet); import/save operations round-trip them. Execution order for inherited scripts:

| Phase | Order |
|---|---|
| Pre-request | collection → folder(s) outer→inner → request |
| Post-response | request → folder(s) inner→outer → collection |
| Tests | request → folder(s) inner→outer → collection |

## Autocomplete in the script editors

Script editors (pre-request, post-response, tests) offer built-in
completions as you type — no external language server needed, and no
configuration. Suggestions appear while typing identifiers and after `.`:

- **Flint API members** matched to context: `vars.` / `env.` methods,
  `request.` mutators, `response.` accessors, `crypto.` / `CryptoJS.`
  helpers, `console.`, `assert.`, and full chai-style chains —
  `expect(...).to.` assertions, `.to.be.` getters (`success`, `error`,
  `ok`, …), `.to.have.` (`status`, `header`, `body`, `jsonBodyMember`, …),
  `.to.deep.equal`, `.to.have.all.keys`, and the members of a
  `sendRequest(...)` result.
- **Globals** (`test`, `check`, `expect`, `sendRequest`, `xml2Json`, …),
  common JS builtins/keywords, and starter snippets (named test,
  status assertion, JSON-member assertion, `vars.set`, `sendRequest`,
  logging the body).
- **Built-in JS objects and prototypes**: `JSON.`/`Math.`/`Object.`/
  `Array.`/`String.`/`Number.`/`Date.`/`Promise.` members, String methods
  after known string-returning calls (`response.bodyText().`,
  `vars.get('…').`, `crypto.sha256('…').`, …), Array methods after
  `.split()`/`.map()`/`.filter()` results, and `new Date()` instance
  methods.
- **Variable names** inside `vars.get("…")` / `vars.set("…")` /
  `processEnv("…")` string literals, drawn from the active environment,
  the collection variables, and variables saved by earlier sends.

Navigate with ↑/↓, insert with **Enter** or **Tab**, dismiss with **Esc**;
**Ctrl+Space** forces the list. Because script buffers are in-memory
snippets with no file path, external language servers (e.g. a TypeScript
server from `language-servers/`) do not attach to them — the built-in
provider above is the source of script help by design.

## Variables

Scripts read/write a merged variable map. Precedence (lowest → highest) in a tab send:

1. Process environment (`processEnv`, and OS env values)
2. **Local** vars (per-project, stored by Flint, never in collection files)
3. Selected **environment** file vars
4. **Collection**, then **folder** inherited vars
5. Request pre-request vars (`vars:pre-request`)
6. Script `vars.set` values from earlier scripts in the pipeline

| API | Behaviour |
|---|---|
| `vars.get(name)` | Value or `undefined` |
| `vars.set(name, value)` | Sets in the merged map. Values are stringified (objects via `JSON.stringify`, `undefined`/`null` → `""`) |
| `vars.has(name)` | Whether the name resolves |
| `vars.unset(name)` / `vars.remove(name)` | Deletes from the merged map; in post-response scripts it also deletes the persisted post-response var |
| `vars.all()` / `vars.toObject()` | Snapshot object of the merged map |
| `env` | Alias of `vars` (same object) |
| `variables` | Alias of `vars` |
| `processEnv(name)` | OS environment lookup (`""` when unset) |

Persistence rules:

- **Pre-request** `vars.set` affects only this send's `{{…}}` expansion; it is not written to any file.
- **Post-response** `vars.set` is saved as a post-response var on the request (template values like `{{res.body.token}}` written by hand in the file are also captured into Local on send). `vars.unset` removes the entry. Both take effect when the request is saved (Ctrl+S).
- In a **collection run**, post-response sets/unsets (script and declarative) capture into the run's Local scope, so later requests in the same run see updated values, and Local is saved when the run completes.

Templates: `{{name}}` in URLs, headers, bodies, and auth fields expands from the merged scopes above. `{{res.status}}`, `{{res.body}}`, `{{res.body.<json.path>}}`, and `{{res.header.<Name>}}` are available in declarative post-response var values.

## The `request` object (pre-request mutation)

Available in all phases; mutations only affect the outgoing request during pre-request scripts (the object is a snapshot afterwards).

| API | Notes |
|---|---|
| `request.method()` / `request.setMethod(m)` | Method is upper-cased |
| `request.url()` / `request.setUrl(u)` / `request.setURL(u)` | |
| `request.header(name)` | First match, case-insensitive; `undefined` if absent |
| `request.setHeader(k, v)` | Replaces the first matching header, or appends |
| `request.addHeader(k, v)` | Always appends (duplicates allowed) |
| `request.removeHeader(k)` | Removes all matches (case-insensitive) |
| `request.headers()` | `[{key, value, enabled}]` in order, chain headers first |
| `request.body()` | Effective body text (raw/GraphQL content; form as `k=v&…`) |
| `request.setBody(textOrObject)` | Objects are JSON-stringified; sets a raw body (clears form/multipart/file) |
| `request.json()` | `JSON.parse(request.body())` |
| `request.toObject()` | `{method, url, headers, body}` snapshot |

## `sendRequest`

`sendRequest(spec)` performs an extra HTTP call through the same engine and **returns the response synchronously** (no `await` needed; `await` also works). It is available in every phase. Template expansion inside the spec uses the script's current variables.

Spec forms:

```js
sendRequest("https://api.example.com/health");

sendRequest({
  method: "POST",                       // default GET
  url: "https://api.example.com/login", // templates expand
  headers: {"Content-Type": "application/json"},   // object…
  // headers: [{key: "X-Trace", value: "1"}],      // …or array
  body: {username: "ada", password: "secret"},     // object → JSON + content-type
  // body: "raw text",
  auth: {type: "bearer", token: "…"},
});
```

`auth` types: `bearer` (`token`), `basic` (`username`, `password`), `apikey` (`key`, `value`, `in` = `header`|`query`, default header), `oauth2` (`tokenUrl`, `clientId`, `clientSecret`, `scope`, `grantType`).

Response shape:

```js
const r = sendRequest({url: "…"});
r.status        // number (also r.code)
r.statusText    // e.g. "200 OK"
r.headers       // [{key, value}]
r.header("X-Request-Id")
r.body          // parsed JSON when the body is JSON, else the raw text
r.bodyText      // also r.text
r.json          // same parsed value as r.body
r.timeMs
```

Non-2xx statuses are returned, not thrown. Network/parse failures throw a JavaScript `Error` — in a test script that fails the enclosing `test()`; in other phases it is logged as a script error.

## The `response` object

Available in post-response and tests scripts.

| API | Notes |
|---|---|
| `response.status()` / `response.code()` | Numeric status |
| `response.body()` | Parsed JSON, or raw text when not JSON |
| `response.bodyText()` / `response.text()` | Raw body string |
| `response.json()` | `JSON.parse` of the body (throws on invalid JSON) |
| `response.header(name)` | Case-insensitive; `undefined` if absent |
| `response.headers()` | `[{key, value}]` |
| `response.headersObject()` | `{name: value}` map |
| `response.timeMs()` | Round-trip milliseconds |
| `response.ok()` | `true` for 2xx |

## Console

`console.log/info/debug/warn/error(...)` append formatted lines to the tab's console log (arguments are stringified; objects as JSON). `console.warn` prefixes `WARN `, `console.error` prefixes `ERROR `. `console.clear()` empties the log captured so far in that script run. Script errors and the send log (`> METHOD URL`, `< STATUS in TIME`) appear in the same log.

## Testing: `test()` and `check()`

```js
test("login works", function() {
  expect(response).to.have.status(200);
  expect(response.body().token).to.be.a("string");
});

check("async is fine too", async function() {
  const r = await Promise.resolve(sendRequest({url: vars.get("baseUrl") + "/ping"}));
  expect(r.status).to.equal(200);
});
```

`test(name, fn)` (alias `check`) records pass when `fn` returns (or its promise resolves) and fail with the thrown message otherwise. Results appear in the response **Tests** view next to declarative assertions. If the script itself fails to parse/run, a single failed `(tests script)` assertion with the error detail is recorded.

## `expect()` reference

Chainable in both orders: `expect(x).to.equal(y)`, `expect(x).to.not.equal(y)`, `expect(x).not.to.equal(y)` all work. Matchers throw `Error` with an “expected …” message on mismatch.

| Matcher | Meaning |
|---|---|
| `.to.equal(e)` / `.eql(e)` / `.deep.equal(e)` | Deep equality |
| `.to.include(s)` / `.includes` / `.contain` / `.contains` | String/array inclusion; object subset match for objects |
| `.to.above(n)` / `.greaterThan` / `.gt` | `>` |
| `.to.below(n)` / `.lessThan` / `.lt` | `<` |
| `.to.least(n)` / `.gte` | `>=` |
| `.to.most(n)` / `.lte` | `<=` |
| `.to.match(pattern)` | RegExp test, or substring for strings |
| `.to.have.length(n)` / `.lengthOf(n)` | `.length` equality |
| `.to.have.property(name[, value])` | Own property exists (and optionally equals) |
| `.to.have.member(v)` / `.members(arr)` | Array membership / all-of |
| `.to.have.keys(arr)` / `.have.all.keys` / `.have.any.keys` | Exact key-set equality |
| `.to.be.oneOf(arr)` | Deep-equal to some entry |
| `.to.be.closeTo(e, delta)` | Numeric closeness |
| `.to.be.string(sub)` | String containing `sub` |
| `.to.respondTo(name)` | `typeof actual[name] === "function"` |
| `.to.be.a(type)` / `.an(type)` | Type name (`"array"`, `"null"`, or `typeof`) |
| `.to.be.instanceOf(ctor)` | `instanceof` check |

Boolean property assertions — these **throw on access** when wrong, so use them as statements (`expect(x).to.be.true;`), exactly like chai:

| Property | Meaning |
|---|---|
| `.to.be.true` / `.false` / `.null` / `.undefined` | Strict identity |
| `.to.be.exist` | Not `undefined`/`null` |
| `.to.be.ok` | Truthy |
| `.to.be.empty` | Empty string/array/object |
| `.to.be.success` / `.to.be.error` | Response-object only: 2xx / ≥400 |

Response fluent assertions (for `expect(response)`):

| Matcher | Meaning |
|---|---|
| `.to.have.status(code)` | Numeric status equality |
| `.to.have.header(name[, value])` | Header present (and equal) |
| `.to.have.body(textOrObject)` | Body text contains string, or deep-equals parsed body |
| `.to.have.jsonBodyMember(path[, value])` | Dotted JSON path exists (and optionally equals) |

All chain words also work after `.be` (`.to.be.above(3)`, `.to.be.equal(5)`, `.to.be.gt(3)`, …).

## `assert()` reference

Node-style assertions; each throws on failure (inside `test()` that records the failure).

| API | Meaning |
|---|---|
| `assert(cond[, msg])` | Truthiness |
| `assert.ok(v[, msg])` | Truthiness |
| `assert.equal(a, b)` / `assert.deepEqual(a, b)` | Deep equality |
| `assert.strictEqual(a, b)` / `assert.notStrictEqual(a, b)` | Identity |
| `assert.notEqual(a, b)` | Not deep-equal |
| `assert.match(str, pattern[, msg])` | RegExp or substring |
| `assert.throws(fn[, msg])` | `fn` must throw |
| `assert.fail(msg)` | Unconditional failure |

## Crypto helpers

Hex-string digests and encodings:

```js
crypto.md5(text)            crypto.sha1(text)
crypto.sha256(text)         crypto.sha512(text)
crypto.hmacSha256(key, text)   // also hmacSha1 / hmacMd5 / hmacSha512
crypto.base64Encode(text)   crypto.base64Decode(b64)
crypto.hexEncode(text)      crypto.hexDecode(hex)
btoa(text)                  atob(b64)   // when not provided by the engine
```

`CryptoJS` subset for Postman-familiar code — `CryptoJS.MD5/SHA1/SHA256/SHA512(x)` and `CryptoJS.HMAC(msg, key, CryptoJS.SHA256)` return word values whose `.toString()` is the hex digest (or encode via `CryptoJS.enc.*`):

```js
const sig = CryptoJS.HMAC(payload, secret, CryptoJS.SHA256).toString();
const hex = CryptoJS.enc.Hex.stringify(CryptoJS.enc.Hex.parse("6869"));
const b64 = CryptoJS.enc.Base64.stringify(CryptoJS.enc.Utf8.parse("hello"));
```

AES with passphrase uses the OpenSSL-compatible format (`Salted__` + salt + AES-CBC ciphertext, base64), matching CryptoJS defaults:

```js
const cipher = CryptoJS.AES.encrypt("secret-text", "pw").toString();
const plain = CryptoJS.AES.decrypt(cipher, "pw").toString(CryptoJS.enc.Utf8);
```

Decrypting with a wrong passphrase throws.

## XML helpers

`xml2Json(text)` (alias `parseXml`) converts XML to an object tree: the root element name is kept (`doc.root.…`), attributes appear as `@_name`, repeated child elements become arrays, leaf elements are their text, and mixed text on an element with children lands in `#text`.

```js
const doc = xml2Json("<root><user name=\"ada\"><age>36</age></user></root>");
doc.root.user["@_name"]; // "ada"
doc.root.user.age;       // "36"
```

## Worked examples

**Token bootstrap (pre-request):** log in, then authorize the real request.

```js
const login = sendRequest({
  method: "POST",
  url: vars.get("baseUrl") + "/login",
  headers: {"Content-Type": "application/json"},
  body: {username: vars.get("user"), password: vars.get("pass")},
});
expect(login.status).to.equal(200);
const token = login.body.token;
request.setHeader("Authorization", "Bearer " + token);
vars.set("token", token);
```

**HMAC signing (pre-request):**

```js
const ts = String(Math.floor(Date.now() / 1000));
const payload = ts + "." + request.method() + "." + request.url();
request.setHeader("X-Timestamp", ts);
request.setHeader("X-Signature", crypto.hmacSha256(vars.get("secret"), payload));
```

**Chaining values (post-response):** capture a token; the next request uses `{{token}}` in its URL or an `Authorization: Bearer {{token}}` header. In a collection run the value is visible to later requests immediately; for single sends it is saved with the request (post-response vars) and captured into Local.

```js
// post-response
vars.set("accessToken", response.body().access_token);
```

**A small test suite (tests):**

```js
test("created", function() {
  expect(response).to.have.status(201);
  expect(response).to.have.header("Location");
  expect(response).to.be.success;
});

test("payload shape", function() {
  const b = response.body();
  expect(b).to.have.property("id");
  expect(b.tags).to.have.members(["new"]);
  expect(response).to.have.jsonBodyMember("meta.total", 1);
  assert.ok(response.timeMs() < 2000, "too slow");
});
```

## Collection runner behaviour

**Run Collection** (and folder/context-menu runs) execute the same per-request pipeline: collection pre-script → request pre-script → send → declarative capture → request post-script → collection post-script → request tests → collection tests. Pass/fail counts include script `test()` results and script errors; per-request assertions and console lines are reported through run progress. Post-response sets/unsets update the run's Local scope (saved at run end).

Known runner differences from single sends: folder-level inheritance (headers/auth/vars **and scripts**) is not applied in runs — only collection scripts and the request's own scripts run. There is also no data-file iteration yet (one pass over the requests, no per-row `data` scope).

## Migrating Postman / Bruno scripts

Postman imports do not carry event scripts over (they are dropped at import); Bruno `.bru` collections keep their scripts verbatim — rewrite calls per this table:

| Postman / Bruno | Flint |
|---|---|
| `pm.environment.get/set/unset/has` | `vars.get/set/unset/has` |
| `pm.collectionVariables.*`, `pm.variables.*` | `vars.*` |
| `bru.getVar/setVar`, `bru.getEnvVar/setEnvVar` | `vars.get/set` (merged scopes) |
| `process.env.X` / `bru.getProcessEnv` | `processEnv("X")` |
| `pm.test(name, fn)` | `test(name, fn)` |
| `pm.expect(x)` | `expect(x)` |
| `pm.response.to.have.status(200)` | `expect(response).to.have.status(200)` |
| `pm.response.to.be.success` | `expect(response).to.be.success` |
| `pm.response.getStatus()` / `res.getStatus()` | `response.status()` |
| `pm.response.json()` / `res.body` | `response.json()` / `response.body()` |
| `pm.response.text()` | `response.text()` |
| `pm.response.headers.get(name)` | `response.header(name)` |
| `pm.request.headers.add(...)` | `request.addHeader(...)` |
| `req.getUrl()` | `request.url()` |
| `await pm.sendRequest(spec)` | `sendRequest(spec)` (synchronous) |

Note the persistence difference: Postman `pm.environment.set` writes the environment file, whereas Flint post-response `vars.set` writes per-request post-response vars (and Local capture in runs). There is no separate writable environment scope in scripts today.

## Limits & security notes

- 5s timeout per script run; no filesystem access; network only via `sendRequest`.
- `setTimeout` is synchronous/immediate (no event-loop waits); async/await works via microtasks (e.g. `await Promise.resolve(...)`, `await sendRequest(...)` patterns).
- Scripts can read every resolved variable (including environment secrets) and OS environment via `processEnv`, and everything they do runs locally when you send/run. **Treat collections from untrusted sources as code** — review pre/post/test scripts before executing them, and avoid logging secret values (console output lands in the tab log).
- `expect` is a curated chai-like subset (documented above), not full chai; `CryptoJS` is a subset (digests, HMAC, AES-passphrase, `enc.Hex/Utf8/Base64`) without WordArray arithmetic.
- No visualizer, no data-driven iterations, and no collection/folder scripts editor UI yet (see collection runner notes).

## Troubleshooting

| Symptom | Likely cause / fix |
|---|---|
| `pm is not defined` / `bru is not defined` | Script uses Postman/Bruno namespaces — rewrite per the migration table. |
| `Tests script error: …` with no test results | Parse/runtime error outside any `test()` — details are in the console log. |
| A `(tests script)` failed assertion | The tests script threw outside a `test()` callback (or timed out). |
| `{{name}}` sent literally | The variable didn't resolve — `console.log(JSON.stringify(vars.all()))` in a pre-request script to inspect the merged map. |
| Token from post-response script missing in the *next manual* send | Post-response vars persist on the request when saved (Ctrl+S) and always capture into Local for runs; check the request's Settings/post-response vars. |
| Collection script seems ignored in a run | Only collection-level scripts run in the runner; folder scripts apply to single sends (see runner notes). |
| Infinite loop cut off | 5s per-script timeout — keep loops bounded; move heavy work out of scripts. |
