package apiclient_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/FlameInTheDark/flint/internal/apiclient"
)

const sampleBru = `meta {
  name: Create user
  type: http
  seq: 2
}

post {
  url: {{baseUrl}}/users/:id
  body: json
  auth: bearer
}

path {
  id: 42
}

query {
  verbose: true
}

headers {
  Content-Type: application/json
  X-Trace: abc
}

auth:bearer {
  token: {{token}}
}

body:json {
  {
    "name": "ada"
  }
}

vars:pre-request {
  userId: 42
}

tests {
  test("creates", function() {
    expect(res.status).to.equal(201);
  });
}

settings {
  timeout: 5000
  followRedirects: false
}
`

func TestBruParse(t *testing.T) {
	req, err := apiclient.ParseBruRequest(sampleBru)
	if err != nil {
		t.Fatal(err)
	}
	if req.Name != "Create user" || req.Method != "POST" || req.Seq != 2 {
		t.Fatalf("meta: %+v", req)
	}
	if !strings.Contains(req.URL, "/users/:id") {
		t.Fatalf("url = %q", req.URL)
	}
	if len(req.Params) != 2 || req.Params[0].Type != "path" || req.Params[1].Type != "query" {
		t.Fatalf("params = %+v", req.Params)
	}
	if len(req.Headers) != 2 {
		t.Fatalf("headers = %+v", req.Headers)
	}
	if req.Auth == nil || req.Auth.Type != apiclient.AuthBearer || req.Auth.Token != "{{token}}" {
		t.Fatalf("auth = %+v", req.Auth)
	}
	if !strings.Contains(req.Body.Content, `"ada"`) || req.Body.ContentType != "application/json" {
		t.Fatalf("body = %+v", req.Body)
	}
	if req.TimeoutMs != 5000 || req.FollowRedirects == nil || *req.FollowRedirects {
		t.Fatalf("settings = timeout %d follow %v", req.TimeoutMs, req.FollowRedirects)
	}
	if !strings.Contains(req.Tests, "creates") {
		t.Fatal("tests block lost")
	}
}

func TestBruRoundTrip(t *testing.T) {
	req, err := apiclient.ParseBruRequest(sampleBru)
	if err != nil {
		t.Fatal(err)
	}
	out := apiclient.RequestToBru(req)
	req2, err := apiclient.ParseBruRequest(out)
	if err != nil {
		t.Fatalf("reparse failed: %v\n%s", err, out)
	}
	if req2.Name != req.Name || req2.Method != req.Method || req2.URL != req.URL ||
		len(req2.Headers) != len(req.Headers) || len(req2.Params) != len(req.Params) ||
		req2.Body.Content != req.Body.Content || req2.Auth.Token != req.Auth.Token {
		t.Fatalf("round trip mismatch:\nfirst:\n%s\nsecond:\n%s", sampleBru, out)
	}
	// Unknown blocks survive.
	req.ExtraBlocks = map[string]*apiclient.Block{
		"x-custom": {Name: "x-custom", Lines: []string{"foo: bar"}},
	}
	out2 := apiclient.RequestToBru(req)
	if !strings.Contains(out2, "x-custom {") {
		t.Fatalf("unknown block dropped:\n%s", out2)
	}
}

func TestTemplating(t *testing.T) {
	scopes := apiclient.Scopes{
		{"host": "localhost:9", "who": "process"},
	}
	scopes = append(scopes, map[string]string{"who": "env", "base": "http://{{host}}/api"})
	got := apiclient.ResolveTemplate("{{base}}/x/{{who}}/{{$timestamp}}", scopes)
	if !strings.HasPrefix(got, "http://localhost:9/api/x/env/") {
		t.Fatalf("resolved = %q", got)
	}
	if missing := apiclient.MissingVars("{{nope}}/{{host}}", scopes); len(missing) != 1 || missing[0] != "nope" {
		t.Fatalf("missing = %v", missing)
	}
}

func TestExecuteAgainstTestServer(t *testing.T) {
	var gotPath, gotQuery, gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.Query().Get("verbose")
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "abc-123")
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"id":42,"name":"ada"}`))
	}))
	defer srv.Close()

	req := &apiclient.Request{
		Name: "t", Method: "POST", URL: "{{baseUrl}}/users/:id",
		Params: []apiclient.Param{
			{Key: "id", Value: "42", Type: "path", Enabled: true},
			{Key: "verbose", Value: "true", Type: "query", Enabled: true},
		},
		Auth: &apiclient.Auth{Type: apiclient.AuthBearer, Token: "{{token}}"},
		Body: apiclient.Body{Kind: apiclient.BodyRaw, ContentType: "application/json", Content: `{"name":"ada"}`},
		Assertions: []apiclient.Assertion{
			{Kind: apiclient.AssertStatus, Value: "201"},
			{Kind: apiclient.AssertHeader, Header: "X-Request-Id"},
			{Kind: apiclient.AssertJSONPath, Path: "$.name", Operator: "eq", Value: "ada"},
			{Kind: apiclient.AssertResponseTime, Operator: "lt", Value: "5000"},
		},
	}
	scopes := apiclient.Scopes{map[string]string{"baseUrl": srv.URL, "token": "sekret"}}
	resp, err := apiclient.Execute(context.Background(), req, nil, scopes, apiclient.ExecuteOptions{Jar: apiclient.NewCookieJar()})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 201 || gotPath != "/users/42" || gotQuery != "true" || gotAuth != "Bearer sekret" || !strings.Contains(gotBody, "ada") {
		t.Fatalf("exchange wrong: status=%d path=%s q=%s auth=%s body=%s", resp.StatusCode, gotPath, gotQuery, gotAuth, gotBody)
	}
	for _, r := range apiclient.Evaluate(req, resp) {
		if r.Passed == nil || !*r.Passed {
			t.Errorf("assertion %+v failed: %s", r, r.Detail)
		}
	}
}

func TestImportPostman(t *testing.T) {
	data := []byte(`{
  "info": {"name": "demo"},
  "item": [
    {"name": "Auth", "item": [
      {"name": "Login", "request": {
        "method": "POST",
        "header": [{"key": "Content-Type", "value": "application/json"}],
        "url": {"raw": "{{base}}/login", "query": [{"key": "next", "value": "/home"}]},
        "body": {"mode": "raw", "raw": "{\"u\":1}"},
        "auth": {"type": "bearer", "bearer": [{"key": "token", "value": "t0k", "type": "string"}]}
      }}
    ]}
  ]
}`)
	c, err := apiclient.ImportPostman(data)
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "demo" || len(c.Items) != 1 || c.Items[0].Folder == nil {
		t.Fatalf("collection shape wrong: %+v", c)
	}
	req := c.Items[0].Folder.Items[0].Request
	if req == nil || req.Method != "POST" || req.Auth.Token != "t0k" || len(req.Params) != 1 {
		t.Fatalf("request = %+v", req)
	}
}

func TestImportOpenAPI(t *testing.T) {
	spec := []byte(`
openapi: 3.0.3
info:
  title: Pet API
  version: "1"
servers:
  - url: http://localhost:8080/api
paths:
  /pets/{id}:
    get:
      summary: Get pet
      tags: [pets]
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: integer
            example: 7
      responses:
        '200':
          description: ok
    post:
      summary: Create pet
      tags: [pets]
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                name:
                  type: string
                  example: rex
      responses:
        '201':
          description: created
`)
	c, err := apiclient.ImportOpenAPI(spec)
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "Pet API" || len(c.Environments) != 1 || c.Environments[0].Vars["baseUrl"].Value != "http://localhost:8080/api" {
		t.Fatalf("collection = %+v envs=%+v", c, c.Environments)
	}
	if len(c.Items) == 0 || c.Items[0].Folder == nil || len(c.Items[0].Folder.Items) != 2 {
		t.Fatalf("expected pets folder with 2 requests: %+v", c.Items)
	}
	get := c.Items[0].Folder.Items[0].Request
	if get.Method != "GET" || !strings.Contains(get.URL, ":id") || len(get.Params) != 1 || get.Params[0].Value != "7" {
		t.Fatalf("get = %+v", get)
	}
	post := c.Items[0].Folder.Items[1].Request
	if !strings.Contains(post.Body.Content, "rex") {
		t.Fatalf("post body = %+q", post.Body.Content)
	}
}

func TestCurlParseAndGenerate(t *testing.T) {
	req, err := apiclient.ParseCurl(`curl -X PUT https://api.example.com/items/3 -H 'Content-Type: application/json' -H 'X-Key: v' -u bob:pw --data-raw '{"a":1}'`)
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != "PUT" || req.URL != "https://api.example.com/items/3" || req.Auth.Username != "bob" {
		t.Fatalf("curl request = %+v auth=%+v", req, req.Auth)
	}
	if !strings.Contains(req.Body.Content, `"a":1`) {
		t.Fatalf("body = %+v", req.Body)
	}
	out, err := apiclient.ToCurl(req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "curl") || !strings.Contains(out, "-X PUT") {
		t.Fatalf("generated curl = %q", out)
	}
	reparsed, err := apiclient.ParseCurl(out)
	if err != nil {
		t.Fatalf("reparse generated curl: %v (%q)", err, out)
	}
	if reparsed.Method != "PUT" || !strings.Contains(reparsed.Body.Content, `"a":1`) {
		t.Fatalf("reparsed = %+v", reparsed)
	}
}

func TestCollectionSaveLoad(t *testing.T) {
	dir := t.TempDir()
	req := &apiclient.Request{Name: "Hello World", Method: "GET", URL: "{{baseUrl}}/hi"}
	path := apiclient.UniqueRequestPath(dir, req.Name)
	if !strings.HasSuffix(path, "hello-world.api") {
		t.Fatalf("path = %s", path)
	}
	if err := apiclient.SaveRequestFile(req, path); err != nil {
		t.Fatal(err)
	}
	env := &apiclient.Environment{Name: "Local", Vars: map[string]apiclient.Var{"baseUrl": {Value: "http://localhost:1"}}}
	if err := apiclient.SaveEnvironment(dir+"/environments", "test", env, nil); err != nil {
		t.Fatal(err)
	}
	c, err := apiclient.LoadCollection(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Items) != 1 || c.Items[0].Request == nil || c.Items[0].Request.Name != "Hello World" {
		t.Fatalf("loaded = %+v", c.Items)
	}
	if len(c.Environments) != 1 || c.Environments[0].Vars["baseUrl"].Value != "http://localhost:1" {
		t.Fatalf("envs = %+v", c.Environments)
	}
	// JSON sanity for exported postman.
	out, err := apiclient.ExportPostman(c)
	if err != nil || !json.Valid(out) {
		t.Fatalf("postman export invalid: %v", err)
	}
}
