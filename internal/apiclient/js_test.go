package apiclient

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRunPreRequestScriptSetsVars(t *testing.T) {
	vars := map[string]string{"host": "old"}
	updated, logs, err := RunPreRequestScript(`vars.set("host", "example.com"); console.log("pre", vars.get("host"))`, vars)
	if err != nil {
		t.Fatal(err)
	}
	if updated["host"] != "example.com" {
		t.Fatalf("updated host = %q, want example.com (vars=%v)", updated["host"], updated)
	}
	if vars["host"] != "old" {
		t.Fatalf("caller vars mutated: %q", vars["host"])
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "pre example.com") {
		t.Fatalf("logs = %v, want [pre example.com]", logs)
	}
}

func TestRunPostAndTestScripts(t *testing.T) {
	resp := &Response{
		StatusCode: 200,
		Status:     "200 OK",
		Headers:    []KV{{Key: "X-Test", Value: "yes"}},
		Body:       []byte(`{"ok":true}`),
		Elapsed:    12 * time.Millisecond,
	}
	out, err := RunPostResponseScript(`vars.set("token", "abc")`, nil, resp)
	if err != nil {
		t.Fatal(err)
	}
	if out.SetVars["token"] != "abc" {
		t.Fatalf("setVars = %v, want token=abc", out.SetVars)
	}
	tests, _, err := RunTestScript(`
		test("status ok", function() { expect(response.status()).to.equal(200) });
		test("body ok", function() { expect(response.body().ok).to.equal(true) });
		test("header", function() { expect(response.header("x-test")).to.equal("yes") });
	`, out.SetVars, resp)
	if err != nil {
		t.Fatal(err)
	}
	if len(tests) != 3 {
		t.Fatalf("tests = %+v, want 3", tests)
	}
	for _, tc := range tests {
		if tc.Passed == nil || !*tc.Passed {
			t.Errorf("test %q failed: %s", tc.Value, tc.Detail)
		}
	}
}

func TestRunTestScriptFailure(t *testing.T) {
	resp := &Response{StatusCode: 200}
	tests, _, err := RunTestScript(`test("bad", function() { expect(1).to.equal(2) })`, nil, resp)
	if err != nil {
		t.Fatal(err)
	}
	if len(tests) != 1 || tests[0].Passed == nil || *tests[0].Passed {
		t.Fatalf("tests = %+v, want one failure", tests)
	}
	if !strings.Contains(tests[0].Detail, "expected") {
		t.Fatalf("detail = %q, want expectation message", tests[0].Detail)
	}
}

func TestRunScriptTimeout(t *testing.T) {
	env := newScriptEnv(nil, nil, &ScriptOptions{Timeout: 100 * time.Millisecond})
	_, _, err := env.run("while (true) {}")
	if err == nil {
		t.Fatal("infinite loop script did not time out")
	}
}

func TestRunScriptSyntaxError(t *testing.T) {
	if _, _, err := RunPreRequestScript("{", nil); err == nil {
		t.Fatal("syntax error script did not error")
	}
}

func TestRunPreRequestScriptMutatesRequest(t *testing.T) {
	req := &Request{
		Method:  "GET",
		URL:     "https://old.example/x",
		Headers: []KV{{Key: "X-A", Value: "1", Enabled: true}},
	}
	updated, _, err := RunPreRequestScript(`
		request.setMethod("post");
		request.setUrl("https://new.example/y");
		request.setHeader("x-a", "9");
		request.addHeader("X-B", "2");
		request.removeHeader("X-B");
		request.setBody({hello: "world"});
		vars.set("u", request.url());
		vars.set("m", request.method());
	`, nil, &ScriptOptions{Request: req})
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != "POST" || req.URL != "https://new.example/y" {
		t.Fatalf("request after script = %s %s", req.Method, req.URL)
	}
	if len(req.Headers) != 1 || req.Headers[0].Key != "X-A" || req.Headers[0].Value != "9" {
		t.Fatalf("headers after script = %+v", req.Headers)
	}
	if req.Body.Kind != BodyRaw || req.Body.Content != `{"hello":"world"}` {
		t.Fatalf("body after script = %+v", req.Body)
	}
	if updated["u"] != "https://new.example/y" || updated["m"] != "POST" {
		t.Fatalf("vars from request getters = %v", updated)
	}
}

func TestVarsUnsetHasAll(t *testing.T) {
	updated, _, err := RunPreRequestScript(`
		vars.unset("gone");
		vars.set("seenGone", vars.has("gone"));
		vars.set("seenKeep", vars.has("keep"));
	`, map[string]string{"keep": "1", "gone": "2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := updated["gone"]; ok {
		t.Fatalf("gone still present: %v", updated)
	}
	if updated["keep"] != "1" || updated["seenKeep"] != "true" || updated["seenGone"] != "false" {
		t.Fatalf("updated = %v", updated)
	}

	out, err := RunPostResponseScript(`vars.unset("token"); vars.set("other", "x")`,
		map[string]string{"token": "abc"}, &Response{StatusCode: 200})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.DeletedVars) != 1 || out.DeletedVars[0] != "token" {
		t.Fatalf("deleted = %v, want [token]", out.DeletedVars)
	}
	if out.SetVars["other"] != "x" {
		t.Fatalf("setVars = %v", out.SetVars)
	}
}

func TestSendRequestFromScript(t *testing.T) {
	var gotPath, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		var in map[string]string
		_ = json.Unmarshal(b, &in)
		w.Header().Set("X-Echo", "yes")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		out, _ := json.Marshal(map[string]any{"hello": in["hello"], "n": 2})
		_, _ = w.Write(out)
	}))
	defer srv.Close()

	sender := func(ctx context.Context, req *Request, vars map[string]string) (*Response, error) {
		return Execute(ctx, req, nil, Scopes{vars}, ExecuteOptions{})
	}
	resp := &Response{StatusCode: 200, Status: "200 OK"}
	out, err := RunPostResponseScript(`
		const r = sendRequest({method: "POST", url: vars.get("base") + "/echo", headers: {"Content-Type": "application/json"}, body: {hello: "world"}});
		vars.set("sentStatus", r.status);
		vars.set("sentHello", r.body.hello);
		test("sendrequest ok", function() {
			expect(r.status).to.equal(200);
			expect(r.header("x-echo")).to.equal("yes");
			expect(r.body.n).to.equal(2);
		});
	`, map[string]string{"base": srv.URL}, resp, &ScriptOptions{Send: sender})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/echo" || !strings.Contains(gotBody, `"world"`) {
		t.Fatalf("server saw path=%q body=%q", gotPath, gotBody)
	}
	if out.SetVars["sentStatus"] != "200" || out.SetVars["sentHello"] != "world" {
		t.Fatalf("setVars = %v", out.SetVars)
	}
	if len(out.Tests) != 1 || out.Tests[0].Passed == nil || !*out.Tests[0].Passed {
		t.Fatalf("tests = %+v", out.Tests)
	}
}

func TestExpectFullFeatured(t *testing.T) {
	resp := &Response{
		StatusCode: 200,
		Status:     "200 OK",
		Headers:    []KV{{Key: "X-Test", Value: "yes"}},
		Body:       []byte(`{"user":{"name":"ada","roles":["dev","ops"]},"n":3}`),
	}
	tests, _, err := RunTestScript(`
		test("be true getter", function() { expect(2 > 1).to.be.true; expect(1 === 2).not.to.be.true; });
		test("lengths", function() { expect([1, 2, 3]).to.have.length(3); expect("abcd").to.have.lengthOf(4); });
		test("property and include", function() {
			const b = response.body();
			expect(b).to.have.property("user");
			expect(b.user).to.have.property("name", "ada");
			expect(b.user.roles).to.include("dev");
		});
		test("response fluent", function() {
			expect(response).to.have.status(200);
			expect(response).to.have.header("x-test", "yes");
			expect(response).to.be.success;
			expect(response).to.have.jsonBodyMember("user.name", "ada");
			expect(response).to.have.body("ada");
			expect(response.ok()).to.be.true;
		});
		test("matchers", function() {
			expect(5).to.be.above(3);
			expect(5).to.be.least(5);
			expect("hello").to.match(/ell/);
			expect(["a", "b"]).to.have.members(["b"]);
			expect({a: 1}).to.deep.equal({a: 1});
			expect("abc").to.be.a("string");
		});
		test("assert global", function() {
			assert.ok(response.ok());
			assert.equal(1 + 1, 2);
			assert.match("hello world", /wor/);
			assert.throws(function() { throw new Error("boom"); });
		});
	`, nil, resp)
	if err != nil {
		t.Fatal(err)
	}
	if len(tests) != 6 {
		t.Fatalf("tests = %+v, want 6", tests)
	}
	for _, tc := range tests {
		if tc.Passed == nil || !*tc.Passed {
			t.Errorf("test %q failed: %s", tc.Value, tc.Detail)
		}
	}

	failed, _, err := RunTestScript(`test("bad bool", function() { expect(false).to.be.true })`, nil, resp)
	if err != nil {
		t.Fatal(err)
	}
	if len(failed) != 1 || failed[0].Passed == nil || *failed[0].Passed {
		t.Fatalf("tests = %+v, want one failure (be.true getter must throw)", failed)
	}
	if !strings.Contains(failed[0].Detail, "to be true") {
		t.Fatalf("detail = %q", failed[0].Detail)
	}
}

func TestAsyncTestFunction(t *testing.T) {
	tests, _, err := RunTestScript(`
		test("async ok", async function() {
			const v = await Promise.resolve(41);
			expect(v + 1).to.equal(42);
		});
	`, nil, &Response{StatusCode: 200})
	if err != nil {
		t.Fatal(err)
	}
	if len(tests) != 1 || tests[0].Passed == nil || !*tests[0].Passed {
		t.Fatalf("tests = %+v, want async test to pass", tests)
	}
}

func TestCryptoAndXmlHelpers(t *testing.T) {
	updated, _, err := RunPreRequestScript(`
		vars.set("sha", crypto.sha256("abc"));
		vars.set("hmac", crypto.hmacSha256("key", "The quick brown fox jumps over the lazy dog"));
		vars.set("b64", crypto.base64Encode("hello"));
		vars.set("roundtripB64", crypto.base64Decode(crypto.base64Encode("hello")));
		const enc = CryptoJS.AES.encrypt("secret-text", "pw").toString();
		vars.set("dec", CryptoJS.AES.decrypt(enc, "pw").toString(CryptoJS.enc.Utf8));
		const doc = xml2Json("<root><user name=\"ada\"><age>36</age></user></root>");
		vars.set("xmlName", doc.root.user["@_name"]);
		vars.set("xmlAge", doc.root.user.age);
	`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if updated["sha"] != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("sha256 = %q", updated["sha"])
	}
	if updated["hmac"] != "f7bc83f430538424b13298e6aa6fb143ef4d59a14946175997479dbc2d1a3cd8" {
		t.Fatalf("hmac = %q", updated["hmac"])
	}
	if updated["b64"] != "aGVsbG8=" || updated["roundtripB64"] != "hello" {
		t.Fatalf("b64 = %q / %q", updated["b64"], updated["roundtripB64"])
	}
	if updated["dec"] != "secret-text" {
		t.Fatalf("aes roundtrip = %q", updated["dec"])
	}
	if updated["xmlName"] != "ada" || updated["xmlAge"] != "36" {
		t.Fatalf("xml = %q / %q", updated["xmlName"], updated["xmlAge"])
	}
}

func TestScriptConsoleVarAliasesAndProcessEnv(t *testing.T) {
	t.Setenv("FLINT_SCRIPT_TEST_VALUE", "hello-env")
	updated, logs, err := RunPreRequestScript(`
		console.log("gone");
		console.clear();
		console.warn("w", 1);
		console.error("e");
		console.debug("d");
		env.set("viaEnv", "1");
		vars.set("viaVars", variables.get("viaEnv"));
		vars.remove("temp");
		vars.set("pe", processEnv("FLINT_SCRIPT_TEST_VALUE"));
		vars.set("allVia", vars.all().viaVars);
	`, map[string]string{"temp": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 3 || logs[0] != "WARN w 1" || logs[1] != "ERROR e" || logs[2] != "d" {
		t.Fatalf("logs = %v, want [WARN w 1 ERROR e d] (clear drops earlier lines)", logs)
	}
	if updated["viaVars"] != "1" || updated["pe"] != "hello-env" || updated["allVia"] != "1" {
		t.Fatalf("updated = %v", updated)
	}
	if _, ok := updated["temp"]; ok {
		t.Fatalf("vars.remove did not delete temp: %v", updated)
	}
}

func TestRequestGettersAndAliases(t *testing.T) {
	req := &Request{
		Method: "PUT", URL: "https://api.example/x",
		Headers: []KV{{Key: "X-A", Value: "1", Enabled: true}},
		Body:    Body{Kind: BodyRaw, Content: `{"a":1}`},
	}
	updated, _, err := RunPreRequestScript(`
		vars.set("h", request.header("x-a"));
		vars.set("n", request.headers().length);
		vars.set("b", request.body());
		vars.set("aj", request.json().a);
		request.setURL("https://api.example/y");
		vars.set("objUrl", request.toObject().url);
	`, nil, &ScriptOptions{Request: req})
	if err != nil {
		t.Fatal(err)
	}
	if updated["h"] != "1" || updated["n"] != "1" || updated["b"] != `{"a":1}` || updated["aj"] != "1" {
		t.Fatalf("getters = %v", updated)
	}
	if req.URL != "https://api.example/y" || updated["objUrl"] != "https://api.example/y" {
		t.Fatalf("setURL/toObject url = %q / %q", req.URL, updated["objUrl"])
	}
}

func TestResponseAccessorsAndBeGetters(t *testing.T) {
	resp := &Response{
		StatusCode: 201, Status: "201 Created",
		Headers: []KV{{Key: "X-A", Value: "v"}},
		Body:    []byte(`{"a":2}`),
		Elapsed: 5 * time.Millisecond,
	}
	tests, _, err := RunTestScript(`
		test("accessors", function() {
			expect(response.code()).to.equal(201);
			expect(response.text()).to.equal("{\"a\":2}");
			expect(response.json().a).to.equal(2);
			expect(response.headersObject()["X-A"]).to.equal("v");
			expect(response.headers()).to.have.length(1);
			expect(response.timeMs()).to.be.least(0);
		});
		test("be getters", function() {
			expect("").to.be.empty;
			expect("x").not.to.be.empty;
			expect(null).to.be.null;
			expect(undefined).to.be.undefined;
			expect(undefined).not.to.be.exist;
			expect(1).to.be.ok;
			expect(0).not.to.be.ok;
			expect(false).to.be.false;
		});
	`, nil, resp)
	if err != nil {
		t.Fatal(err)
	}
	if len(tests) != 2 {
		t.Fatalf("tests = %+v, want 2", tests)
	}
	for _, tc := range tests {
		if tc.Passed == nil || !*tc.Passed {
			t.Errorf("test %q failed: %s", tc.Value, tc.Detail)
		}
	}
}

func TestExpectRemainingMatchers(t *testing.T) {
	resp := &Response{StatusCode: 200, Body: []byte(`{"a":2}`)}
	tests, _, err := RunTestScript(`
		test("aliases", function() {
			expect(5).to.be.gt(3);
			expect(5).to.be.lt(9);
			expect(5).to.be.gte(5);
			expect(5).to.be.lte(5);
			expect(5).to.be.greaterThan(3);
			expect(5).to.be.lessThan(9);
			expect({a: 1}).to.eql({a: 1});
			expect([1, 2]).to.includes(2);
			expect("hello world").to.contains("world");
			expect("hello").to.match("ell");
		});
		test("objects", function() {
			expect({a: 1, b: {c: 2}}).to.include({b: {c: 2}});
			expect({a: 1, b: 2}).to.have.all.keys(["b", "a"]);
			expect({a: 1, b: 2}).to.have.any.keys(["a", "b"]);
			expect([1, 2, 3]).to.have.member(2);
			expect([1, 2, 3]).to.have.lengthOf(3);
		});
		test("misc matchers", function() {
			expect([2, 4]).to.be.oneOf([[1, 2], [2, 4]]);
			expect(3.14).to.be.closeTo(3.1, 0.1);
			expect("hello").to.be.string("ell");
			expect({f: function() {}}).to.respondTo("f");
			expect([1]).to.be.an("array");
			expect({}).to.be.instanceOf(Object);
			expect(5).to.be.equal(5);
		});
		test("response negation and body object", function() {
			expect(response).to.not.to.have.status(404);
			expect(response).to.have.body({a: 2});
		});
		test("assert forms", function() {
			assert(response.status() === 200, "status should be 200");
			assert.strictEqual(2, 2);
			assert.notEqual(1, 2);
			assert.notStrictEqual(1, "1");
			assert.deepEqual({a: [1]}, {a: [1]});
			assert.throws(function() { assert.fail("boom"); });
		});
	`, nil, resp)
	if err != nil {
		t.Fatal(err)
	}
	if len(tests) != 5 {
		t.Fatalf("tests = %+v, want 5", tests)
	}
	for _, tc := range tests {
		if tc.Passed == nil || !*tc.Passed {
			t.Errorf("test %q failed: %s", tc.Value, tc.Detail)
		}
	}
}

func TestSendRequestFormsAndErrors(t *testing.T) {
	authByPath := map[string]string{}
	arrByPath := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authByPath[r.URL.Path] = r.Header.Get("Authorization")
		arrByPath[r.URL.Path] = r.Header.Get("X-Arr")
		if r.URL.Path == "/missing" {
			w.WriteHeader(404)
			_, _ = w.Write([]byte("no"))
			return
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	sender := func(ctx context.Context, req *Request, vars map[string]string) (*Response, error) {
		return Execute(ctx, req, nil, Scopes{vars}, ExecuteOptions{})
	}
	out, err := RunPostResponseScript(`
		const s1 = sendRequest(vars.get("base") + "/str");
		const s2 = sendRequest({url: vars.get("base") + "/bearer", auth: {type: "bearer", token: "tok"}});
		const s3 = sendRequest({url: vars.get("base") + "/arr", headers: [{key: "X-Arr", value: "1"}]});
		const s4 = sendRequest({url: vars.get("base") + "/missing"});
		vars.set("codes", [s1.status, s2.status, s3.status, s4.status].join(","));
	`, map[string]string{"base": srv.URL}, &Response{StatusCode: 200}, &ScriptOptions{Send: sender})
	if err != nil {
		t.Fatal(err)
	}
	if out.SetVars["codes"] != "200,200,200,404" {
		t.Fatalf("codes = %q (404 must return, not throw)", out.SetVars["codes"])
	}
	if authByPath["/bearer"] != "Bearer tok" {
		t.Fatalf("bearer auth = %q", authByPath["/bearer"])
	}
	if arrByPath["/arr"] != "1" {
		t.Fatalf("array header = %q", arrByPath["/arr"])
	}
	if _, _, err := RunPreRequestScript(`sendRequest("https://example.com")`, nil); err == nil {
		t.Fatal("sendRequest without a sender must error")
	}
}

func TestCryptoMoreXmlTimerAndBtoa(t *testing.T) {
	updated, _, err := RunPreRequestScript(`
		vars.set("md5", crypto.md5("abc"));
		vars.set("sha1", crypto.sha1("abc"));
		vars.set("sha512", crypto.sha512("abc"));
		vars.set("hex", crypto.hexEncode("hi"));
		vars.set("unhex", crypto.hexDecode("6869"));
		vars.set("cjsha", CryptoJS.SHA256("abc").toString());
		vars.set("cjhmac", CryptoJS.HMAC("The quick brown fox jumps over the lazy dog", "key", CryptoJS.SHA256).toString());
		vars.set("cjhex", CryptoJS.enc.Hex.stringify(CryptoJS.enc.Hex.parse("6869")));
		vars.set("cjb64", CryptoJS.enc.Base64.stringify(CryptoJS.enc.Utf8.parse("hello")));
		vars.set("btoa", btoa("hello"));
		vars.set("atob", atob("aGVsbG8="));
		setTimeout(function() { vars.set("timer", "ran"); }, 5000);
		clearTimeout(1);
		const doc = parseXml("<r><i>1</i><i>2</i><a x=\"1\">text</a></r>");
		vars.set("xmlSecond", doc.r.i[1]);
		vars.set("xmlText", doc.r.a["#text"]);
		vars.set("xmlAttr", doc.r.a["@_x"]);
	`, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"md5":     "900150983cd24fb0d6963f7d28e17f72",
		"sha1":    "a9993e364706816aba3e25717850c26c9cd0d89d",
		"sha512":  "ddaf35a193617abacc417349ae20413112e6fa4e89a97ea20a9eeee64b55d39a2192992a274fc1a836ba3c23a3feebbd454d4423643ce80e2a9ac94fa54ca49f",
		"hex":     "6869",
		"unhex":   "hi",
		"cjsha":   "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
		"cjhmac":  "f7bc83f430538424b13298e6aa6fb143ef4d59a14946175997479dbc2d1a3cd8",
		"cjhex":   "6869",
		"cjb64":   "aGVsbG8=",
		"btoa":    "aGVsbG8=",
		"atob":    "hello",
		"timer":   "ran",
		"xmlSecond": "2",
		"xmlText":   "text",
		"xmlAttr":   "1",
	}
	for k, v := range want {
		if updated[k] != v {
			t.Errorf("%s = %q, want %q", k, updated[k], v)
		}
	}
}
