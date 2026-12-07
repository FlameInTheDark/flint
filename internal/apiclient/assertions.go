package apiclient

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Assertion kinds (stored in the .bru `assertions` block as JSON).
const (
	AssertStatus       = "status"
	AssertHeader       = "header"      // existence
	AssertHeaderValue  = "headerValue" // compare header value
	AssertBodyContains = "bodyContains"
	AssertJSONPath     = "jsonPath"
	AssertResponseTime = "responseTime"
)

// assertionsBlock renders the Flint declarative-assertions block.
func assertionsBlock(req *Request) *Block {
	if len(req.Assertions) == 0 {
		return nil
	}
	clean := make([]Assertion, len(req.Assertions))
	for i, a := range req.Assertions {
		a.Passed = nil
		a.Detail = ""
		clean[i] = a
	}
	data, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return nil
	}
	return textBlock("assertions", "", string(data))
}

func parseAssertionsBlock(req *Request, blk *Block) {
	var list []Assertion
	if err := json.Unmarshal([]byte(blk.Text()), &list); err == nil {
		req.Assertions = list
	}
}

// Evaluate runs declarative assertions against a response, filling
// Passed/Detail on copies (the request's slice is not mutated).
func Evaluate(req *Request, resp *Response) []Assertion {
	if req == nil || resp == nil {
		return nil
	}
	out := make([]Assertion, len(req.Assertions))
	for i, a := range req.Assertions {
		r := a
		pass, detail := evalOne(r, resp)
		r.Passed = &pass
		r.Detail = detail
		out[i] = r
	}
	return out
}

func evalOne(a Assertion, resp *Response) (bool, string) {
	switch a.Kind {
	case AssertStatus:
		want, err := strconv.Atoi(strings.TrimSpace(a.Value))
		if err != nil {
			return false, fmt.Sprintf("bad expected status %q", a.Value)
		}
		if resp.StatusCode == want {
			return true, fmt.Sprintf("status %d", resp.StatusCode)
		}
		return false, fmt.Sprintf("status %d, want %d", resp.StatusCode, want)
	case AssertHeader:
		for _, h := range resp.Headers {
			if strings.EqualFold(h.Key, a.Header) {
				return true, "header present"
			}
		}
		return false, fmt.Sprintf("header %q missing", a.Header)
	case AssertHeaderValue:
		val := ""
		found := false
		for _, h := range resp.Headers {
			if strings.EqualFold(h.Key, a.Header) {
				val = h.Value
				found = true
			}
		}
		if !found {
			return false, fmt.Sprintf("header %q missing", a.Header)
		}
		return compare(a.Operator, val, a.Value)
	case AssertBodyContains:
		body := string(resp.Body)
		if strings.Contains(body, a.Value) {
			return true, "body contains value"
		}
		return false, "body does not contain value"
	case AssertJSONPath:
		return evalJSONPath(a, resp)
	case AssertResponseTime:
		wantMs, err := strconv.Atoi(strings.TrimSpace(a.Value))
		if err != nil {
			return false, fmt.Sprintf("bad expected ms %q", a.Value)
		}
		got := int(resp.Elapsed.Milliseconds())
		op := a.Operator
		if op == "" {
			op = "lt"
		}
		pass := compareInt(op, got, wantMs)
		return pass, fmt.Sprintf("%dms %s %dms", got, op, wantMs)
	default:
		return false, fmt.Sprintf("unknown assertion kind %q", a.Kind)
	}
}

func compare(op, got, want string) (bool, string) {
	switch op {
	case "", "eq", "equals":
		return got == want, fmt.Sprintf("%q (want %q)", got, want)
	case "neq":
		return got != want, fmt.Sprintf("%q (want != %q)", got, want)
	case "contains":
		return strings.Contains(got, want), fmt.Sprintf("%q contains %q: %v", got, want, strings.Contains(got, want))
	case "exists":
		return true, "exists"
	default:
		// Numeric comparisons when both sides parse.
		gf, gerr := strconv.ParseFloat(got, 64)
		wf, werr := strconv.ParseFloat(want, 64)
		if gerr == nil && werr == nil {
			return compareFloat(op, gf, wf), fmt.Sprintf("%v %s %v", gf, op, wf)
		}
		return false, fmt.Sprintf("unknown operator %q", op)
	}
}

func compareInt(op string, got, want int) bool {
	return compareFloat(op, float64(got), float64(want))
}

func compareFloat(op string, got, want float64) bool {
	switch op {
	case "eq", "equals", "":
		return got == want
	case "neq":
		return got != want
	case "gt":
		return got > want
	case "lt":
		return got < want
	case "gte":
		return got >= want
	case "lte":
		return got <= want
	}
	return false
}

// evalJSONPath resolves a small JSONPath subset: $.a.b[0].c — dotted
// keys and [index] segments only (the declarative UI's grammar).
func evalJSONPath(a Assertion, resp *Response) (bool, string) {
	var doc any
	if err := json.Unmarshal(resp.Body, &doc); err != nil {
		return false, "body is not JSON"
	}
	v, ok := jsonPath(doc, a.Path)
	if !ok {
		return false, fmt.Sprintf("path %q not found", a.Path)
	}
	got := fmt.Sprint(v)
	// JSON numbers decode as float64; render integral floats bare.
	if f, isF := v.(float64); isF && f == float64(int64(f)) {
		got = strconv.FormatInt(int64(f), 10)
	}
	if a.Operator == "exists" || a.Operator == "" && a.Value == "" {
		return true, got
	}
	return compare(a.Operator, got, a.Value)
}

// ResolveResponseTemplate resolves {{res.status}}, {{res.body}},
// {{res.body.<json.path>}} and {{res.header.<Name>}} templates in a
// post-response variable value against the received response.
func ResolveResponseTemplate(value string, resp *Response) string {
	if resp == nil {
		return value
	}
	var bodyDoc any
	bodyParsed := json.Unmarshal(resp.Body, &bodyDoc) == nil
	return templateRe.ReplaceAllStringFunc(value, func(m string) string {
		name := strings.TrimSpace(templateRe.FindStringSubmatch(m)[1])
		switch {
		case name == "res.status":
			return strconv.Itoa(resp.StatusCode)
		case name == "res.body":
			return string(resp.Body)
		case strings.HasPrefix(name, "res.body."):
			if !bodyParsed {
				return m
			}
			p := "$." + strings.TrimPrefix(name, "res.body.")
			v, ok := jsonPath(bodyDoc, p)
			if !ok {
				return m
			}
			if f, isF := v.(float64); isF && f == float64(int64(f)) {
				return strconv.FormatInt(int64(f), 10)
			}
			return fmt.Sprint(v)
		case strings.HasPrefix(name, "res.header."):
			hname := strings.TrimPrefix(name, "res.header.")
			for _, h := range resp.Headers {
				if strings.EqualFold(h.Key, hname) {
					return h.Value
				}
			}
			return m
		}
		return m
	})
}

func jsonPath(doc any, path string) (any, bool) {
	path = strings.TrimSpace(path)
	if path == "$" {
		return doc, true
	}
	if !strings.HasPrefix(path, "$.") && !strings.HasPrefix(path, "$[") {
		return nil, false
	}
	cur := doc
	rest := path[1:] // ".a.b[0].c"
	for rest != "" {
		if strings.HasPrefix(rest, ".") {
			rest = rest[1:]
			j := strings.IndexAny(rest, ".[")
			var key string
			if j < 0 {
				key, rest = rest, ""
			} else {
				key, rest = rest[:j], rest[j:]
			}
			m, ok := cur.(map[string]any)
			if !ok {
				return nil, false
			}
			v, ok := m[key]
			if !ok {
				return nil, false
			}
			cur = v
		} else if strings.HasPrefix(rest, "[") {
			end := strings.IndexByte(rest, ']')
			if end < 0 {
				return nil, false
			}
			num := rest[1:end]
			idx, err := strconv.Atoi(num)
			if err != nil {
				return nil, false
			}
			arr, ok := cur.([]any)
			if !ok || idx < 0 || idx >= len(arr) {
				return nil, false
			}
			cur = arr[idx]
			rest = rest[end+1:]
		} else {
			return nil, false
		}
	}
	return cur, true
}
