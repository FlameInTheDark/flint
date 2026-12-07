// Package apiclient is Flint's HTTP client engine and collection
// model — the non-UI half of the Postman/Bruno-style API tool window.
// Collections live on disk as Flint .api files (text-block layout in the
// spirit of Bruno's, but our own format; legacy .bru files still read, and
// Bruno/Postman export remains available as interchange) so they stay
// git-diffable.
package apiclient

// KV is an enabled/disabled key-value pair (headers, form fields).
type KV struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	Enabled bool   `json:"enabled"`
}

// Param is a query or path parameter.
type Param struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	Type    string `json:"type"` // "query" (default) | "path"
	Enabled bool   `json:"enabled"`
}

// AuthKind selects the auth scheme applied at send time.
type AuthKind string

const (
	AuthNone     AuthKind = ""
	AuthBasic    AuthKind = "basic"
	AuthBearer   AuthKind = "bearer"
	AuthAPIKey   AuthKind = "apikey"
	AuthOAuth2   AuthKind = "oauth2"
	AuthDigest   AuthKind = "digest"
	AuthAWSSigV4 AuthKind = "awsv4"
	AuthNTLM     AuthKind = "ntlm"
)

// Auth is a request/collection/folder auth block. Secret fields hold
// template strings ({{var}}), never resolved values, so .bru files stay
// shareable; resolution happens in Prepare.
type Auth struct {
	Type     AuthKind `json:"type"`
	Username string   `json:"username,omitempty"`
	Password string   `json:"password,omitempty"`
	Token    string   `json:"token,omitempty"`
	Key      string   `json:"key,omitempty"`
	Value    string   `json:"value,omitempty"`
	In       string   `json:"in,omitempty"` // header|query (api key)
	// OAuth2 (client-credentials in v1; auth-code flow later).
	TokenURL     string `json:"token_url,omitempty"`
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	Scope        string `json:"scope,omitempty"`
	GrantType    string `json:"grant_type,omitempty"` // client_credentials|password
}

// BodyKind selects how the request body is built.
type BodyKind string

const (
	BodyNone      BodyKind = ""
	BodyRaw       BodyKind = "raw"
	BodyForm      BodyKind = "form"
	BodyMultipart BodyKind = "multipart"
	BodyGraphQL   BodyKind = "graphql"
	BodyFile      BodyKind = "file"
)

// MultipartPart is one form-data part.
type MultipartPart struct {
	Key         string `json:"key"`
	Value       string `json:"value"`
	Type        string `json:"type"` // text|file
	FilePath    string `json:"file_path,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	Enabled     bool   `json:"enabled"`
}

// Body is the request body specification.
type Body struct {
	Kind        BodyKind        `json:"kind,omitempty"`
	Content     string          `json:"content,omitempty"`      // raw / GraphQL query text
	ContentType string          `json:"content_type,omitempty"` // raw only; "" = inferred from Content/ct header
	Variables   string          `json:"variables,omitempty"`    // GraphQL variables JSON
	Form        []KV            `json:"form,omitempty"`         // urlencoded
	Multipart   []MultipartPart `json:"multipart,omitempty"`
	FilePath    string          `json:"file_path,omitempty"` // binary file upload
}

// Assertion is one declarative response check (the Tests tab compiles
// these to Bruno-style JS in the .bru tests block as well).
type Assertion struct {
	Kind     string `json:"kind"` // status|header|headerValue|bodyContains|jsonPath|responseTime
	Header   string `json:"header,omitempty"`
	Operator string `json:"operator,omitempty"` // eq|neq|contains|exists|gt|lt|gte|lte
	Value    string `json:"value,omitempty"`
	Path     string `json:"path,omitempty"` // JSONPath for jsonPath kind
	// Result is filled by Evaluate (not persisted meaningfully).
	Passed *bool  `json:"passed,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// Request is one saved HTTP request (one .bru file).
type Request struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Method  string  `json:"method"`
	URL     string  `json:"url"`
	Params  []Param `json:"params,omitempty"`
	Headers []KV    `json:"headers,omitempty"`
	Auth    *Auth   `json:"auth,omitempty"`
	Body    Body    `json:"body,omitempty"`

	// PreRequest/PostResponse vars: name → template value. Post-response
	// values may reference the response via {{res.…}} templates and are
	// captured back into the environment after a send.
	VarsPreRequest   []KV `json:"vars_pre_request,omitempty"`
	VarsPostResponse []KV `json:"vars_post_response,omitempty"`

	ScriptPreRequest   string      `json:"script_pre_request,omitempty"`
	ScriptPostResponse string      `json:"script_post_response,omitempty"`
	Tests              string      `json:"tests,omitempty"` // Flint JS tests text
	Assertions         []Assertion `json:"assertions,omitempty"`

	TimeoutMs       int   `json:"timeout_ms,omitempty"` // 0 = 30s default
	FollowRedirects *bool `json:"follow_redirects,omitempty"`
	EncodeURL       bool  `json:"encode_url,omitempty"`
	InsecureVerify  bool  `json:"insecure_verify,omitempty"`

	Description string `json:"description,omitempty"`
	Docs        string `json:"docs,omitempty"`

	// FilePath is the .bru file backing this request ("" = unsaved new).
	FilePath string `json:"-"`
	// Seq orders the request inside its folder (Bruno meta seq).
	Seq int `json:"seq,omitempty"`

	// ExtraBlocks preserves unknown .bru blocks (forward compatibility
	// with Bruno extensions) keyed by block header.
	ExtraBlocks map[string]*Block `json:"extra_blocks,omitempty"`
}

// EffectiveAuth resolves request → folder → collection auth (first set wins).
func EffectiveAuth(req *Auth, chain ...*Auth) *Auth {
	if req != nil && req.Type != AuthNone {
		return req
	}
	for _, a := range chain {
		if a != nil && a.Type != AuthNone {
			return a
		}
	}
	if req != nil {
		return req
	}
	return &Auth{}
}

// Item is one node in a folder/collection tree (folder XOR request),
// preserving on-disk order.
type Item struct {
	Folder  *Folder  `json:"folder,omitempty"`
	Request *Request `json:"request,omitempty"`
}

// Folder is a directory of requests (optionally with folder.bru
// inheritance headers/auth/vars).
type Folder struct {
	Name    string `json:"name"`
	Items   []Item `json:"items,omitempty"`
	Headers []KV   `json:"headers,omitempty"`
	Auth    *Auth  `json:"auth,omitempty"`
	Vars    []KV   `json:"vars,omitempty"`
	Scripts Scripts `json:"scripts,omitempty"`
	DirPath string `json:"-"`
}

// Collection is a root directory with collection.api + environments/.
// Scripts holds the JS script slots shared by requests, folders, and
// collections (inherited scripts run around the request's own).
type Scripts struct {
	PreRequest   string `json:"script_pre_request,omitempty"`
	PostResponse string `json:"script_post_response,omitempty"`
	Tests        string `json:"tests,omitempty"`
}

type Collection struct {
	Name         string         `json:"name"`
	Root         string         `json:"root"`
	Items        []Item         `json:"items,omitempty"`
	Headers      []KV           `json:"headers,omitempty"`
	Auth         *Auth          `json:"auth,omitempty"`
	Vars         []KV           `json:"vars,omitempty"`
	Scripts      Scripts        `json:"scripts,omitempty"`
	Environments []*Environment `json:"environments,omitempty"`
}
