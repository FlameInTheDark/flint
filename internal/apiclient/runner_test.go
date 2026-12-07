package apiclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRunRequestsRunsScripts(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		if r.URL.Path == "/first" {
			_, _ = w.Write([]byte(`{"token":"t1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	first := &Request{
		Name:               "First",
		Method:             "GET",
		URL:                "{{base}}/{{route}}",
		ScriptPreRequest:   ``,
		ScriptPostResponse: `vars.set("session", response.body().token)`,
		Tests:              `test("first ok", function() { expect(response).to.have.status(200) })`,
	}
	second := &Request{
		Name:   "Second",
		Method: "GET",
		URL:    "{{base}}/second/{{session}}",
		Tests:  `test("second ok", function() { expect(response.body().ok).to.be.true }); test("collection post var", function() { expect(vars.get("ckey")).to.equal("yes") })`,
	}

	local := map[string]string{}
	var last RunProgress
	var scriptAssertions int
	RunRequests(context.Background(), []*Request{first, second}, nil,
		Scopes{{"base": srv.URL}}, local, Scripts{
		PreRequest:   `vars.set("route", "first")`,
		PostResponse: `vars.set("ckey", "yes")`,
	}, func(p RunProgress) {
			last = p
			for _, a := range p.Assertions {
				if a.Kind == "script" {
					scriptAssertions++
					if a.Passed == nil || !*a.Passed {
						t.Errorf("script assertion %q failed: %s", a.Value, a.Detail)
					}
				}
			}
		})

	if len(paths) != 2 || paths[0] != "/first" || paths[1] != "/second/t1" {
		t.Fatalf("paths = %v, want [/first /second/t1] (pre/post scripts must feed URLs)", paths)
	}
	if local["session"] != "t1" {
		t.Fatalf("local session = %q, want t1", local["session"])
	}
	if !last.Done || last.Passed != 2 || last.Failed != 0 {
		t.Fatalf("final progress = %+v, want 2 passed 0 failed", last)
	}
	if scriptAssertions != 3 {
		t.Fatalf("script assertions seen = %d, want 3", scriptAssertions)
	}
}

func TestInheritanceScriptsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	scripts := Scripts{
		PreRequest:   `vars.set("a", "1")`,
		PostResponse: `vars.set("b", "2")`,
		Tests:        `test("x", function() {})`,
	}
	if err := SaveInheritanceFile(dir, "collection.api", nil, nil, nil, scripts); err != nil {
		t.Fatal(err)
	}
	c, err := LoadCollection(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.Scripts != scripts {
		t.Fatalf("scripts = %+v, want %+v", c.Scripts, scripts)
	}
}

func TestRunRequestsScriptFailuresCounted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	badTest := &Request{
		Name: "BadTest", Method: "GET", URL: srv.URL,
		Tests: `test("nope", function() { expect(1).to.equal(2) })`,
	}
	badSyntax := &Request{
		Name: "BadSyntax", Method: "GET", URL: srv.URL,
		ScriptPreRequest: "{",
	}
	var last RunProgress
	failedAssertions := 0
	RunRequests(context.Background(), []*Request{badTest, badSyntax}, nil,
		Scopes{{}}, map[string]string{}, Scripts{}, func(p RunProgress) {
			last = p
			for _, a := range p.Assertions {
				if a.Passed != nil && !*a.Passed {
					failedAssertions++
				}
			}
		})
	if !last.Done || last.Passed != 0 || last.Failed != 2 {
		t.Fatalf("final progress = %+v, want 0 passed 2 failed", last)
	}
	if failedAssertions < 2 {
		t.Fatalf("failed script assertions seen = %d, want >= 2", failedAssertions)
	}
}
