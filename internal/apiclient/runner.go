package apiclient

import (
	"context"
	"strings"
)

// RunProgress reports runner progress (called on the goroutine; the UI
// marshals it to the UI thread).
type RunProgress struct {
	Index   int
	Total   int
	Request *Request
	Resp    *Response
	Err     error
	Passed  int
	Failed  int
	Done    bool
	// Assertions holds this request's full results: declarative checks
	// plus JS script test() results (script errors as failed entries).
	Assertions []Assertion
	Logs       []string
}

// RunRequests executes requests sequentially (a collection/folder run),
// reporting each exchange. Per request it runs the full script pipeline
// (pre-request → execute → post-response → tests), mirroring a single
// Send. Post-response vars — declarative templates and JS vars.set —
// capture into the local scope map the caller supplies (mutated in
// place), so later requests in the run see them.
func RunRequests(ctx context.Context, reqs []*Request, authChain []*Auth, scopes Scopes, local map[string]string, collectionScripts Scripts, progress func(RunProgress)) {
	passed, failed := 0, 0
	for i, req := range reqs {
		if ctx.Err() != nil {
			break
		}
		resp, err, assertions, logs := runScriptedRequest(ctx, req, authChain, scopes, local, collectionScripts)
		okAll := err == nil
		for _, a := range assertions {
			if a.Passed == nil || !*a.Passed {
				okAll = false
			}
		}
		if okAll {
			passed++
		} else {
			failed++
		}
		progress(RunProgress{
			Index: i, Total: len(reqs), Request: req, Resp: resp, Err: err,
			Passed: passed, Failed: failed, Assertions: assertions, Logs: logs,
		})
	}
	progress(RunProgress{Total: len(reqs), Passed: passed, Failed: failed, Done: true})
}

// runScriptedRequest executes one request with its JS scripts and returns
// the response, all assertion results, and collected script logs.
func runScriptedRequest(ctx context.Context, req *Request, authChain []*Auth, scopes Scopes, local map[string]string, collectionScripts Scripts) (*Response, error, []Assertion, []string) {
	var assertions []Assertion
	var logs []string

	execReq := cloneRequest(req)
	vars := map[string]string{}
	for _, sc := range scopes {
		for k, v := range sc {
			vars[k] = v
		}
	}
	for k, v := range local {
		vars[k] = v
	}
	sender := func(sctx context.Context, r *Request, scriptVars map[string]string) (*Response, error) {
		snap := make(map[string]string, len(scriptVars))
		for k, v := range scriptVars {
			snap[k] = v
		}
		sc := make(Scopes, 0, len(scopes)+1)
		sc = append(sc, scopes...)
		sc = append(sc, snap)
		return Execute(sctx, r, authChain, sc, ExecuteOptions{Jar: NewCookieJar()})
	}
	scriptFailed := func(name string, err error) {
		f := false
		assertions = append(assertions, Assertion{Kind: "script", Value: name, Passed: &f, Detail: err.Error()})
	}

	for _, s := range []string{collectionScripts.PreRequest, execReq.ScriptPreRequest} {
		if strings.TrimSpace(s) == "" {
			continue
		}
		updated, slog, serr := RunPreRequestScript(s, vars,
			&ScriptOptions{Request: execReq, Send: sender})
		logs = append(logs, slog...)
		vars = updated
		if serr != nil {
			logs = append(logs, "Pre-request script error: "+serr.Error())
			scriptFailed("(pre-request script)", serr)
		}
	}

	execScopes := make(Scopes, 0, len(scopes)+1)
	execScopes = append(execScopes, scopes...)
	execScopes = append(execScopes, vars)
	resp, err := Execute(ctx, execReq, authChain, execScopes, ExecuteOptions{Jar: NewCookieJar()})
	if err != nil {
		return resp, err, assertions, logs
	}

	assertions = append(assertions, Evaluate(execReq, resp)...)

	// Declarative post-response vars capture into local scope.
	for _, kv := range execReq.VarsPostResponse {
		if kv.Enabled {
			v := ResolveResponseTemplate(kv.Value, resp)
			local[kv.Key] = v
			vars[kv.Key] = v
		}
	}

	opts := &ScriptOptions{Request: execReq, Send: sender}
	for _, s := range []string{execReq.ScriptPostResponse, collectionScripts.PostResponse} {
		if strings.TrimSpace(s) == "" {
			continue
		}
		out, serr := RunPostResponseScript(s, vars, resp, opts)
		logs = append(logs, out.Logs...)
		assertions = append(assertions, out.Tests...)
		for k, v := range out.SetVars {
			local[k] = v
			vars[k] = v
		}
		for _, k := range out.DeletedVars {
			delete(local, k)
			delete(vars, k)
		}
		if serr != nil {
			logs = append(logs, "Post-response script error: "+serr.Error())
			scriptFailed("(post-response script)", serr)
		}
	}
	for _, s := range []string{execReq.Tests, collectionScripts.Tests} {
		if strings.TrimSpace(s) == "" {
			continue
		}
		tests, slog, serr := RunTestScript(s, vars, resp, opts)
		logs = append(logs, slog...)
		assertions = append(assertions, tests...)
		if serr != nil {
			logs = append(logs, "Tests script error: "+serr.Error())
			scriptFailed("(tests script)", serr)
		}
	}
	return resp, nil, assertions, logs
}

func cloneRequest(req *Request) *Request {
	if req == nil {
		return nil
	}
	cp := *req
	cp.Headers = append([]KV(nil), req.Headers...)
	cp.Params = append([]Param(nil), req.Params...)
	cp.VarsPreRequest = append([]KV(nil), req.VarsPreRequest...)
	cp.VarsPostResponse = append([]KV(nil), req.VarsPostResponse...)
	cp.Assertions = append([]Assertion(nil), req.Assertions...)
	cp.Body.Form = append([]KV(nil), req.Body.Form...)
	cp.Body.Multipart = append([]MultipartPart(nil), req.Body.Multipart...)
	if req.Auth != nil {
		a := *req.Auth
		cp.Auth = &a
	}
	return &cp
}

// CollectRequests flattens collection items (optionally scoped to one
// folder subtree by pointer identity) into a request list.
func CollectRequests(items []Item) []*Request {
	var out []*Request
	for _, it := range items {
		if it.Request != nil {
			out = append(out, it.Request)
		} else if it.Folder != nil {
			out = append(out, CollectRequests(it.Folder.Items)...)
		}
	}
	return out
}
