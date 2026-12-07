package drivers_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/FlameInTheDark/flint/internal/database"
	_ "github.com/FlameInTheDark/flint/internal/database/all"
)

// TestElasticAPIKeyAuthAndSchemas drives the REST session against a
// test server: the API key (vault-resolved) must arrive as an ApiKey
// Authorization header and _cat/indices must shape the schema list.
func TestElasticAPIKeyAuthAndSchemas(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/":
			_, _ = w.Write([]byte(`{"cluster_name":"test"}`))
		case strings.HasPrefix(r.URL.Path, "/_cat/indices"):
			_, _ = w.Write([]byte(`[{"index":"logs-1"},{"index":"metrics"}]`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()

	p := database.Profile{
		ID: "es1", Name: "ES", Engine: "elasticsearch",
		Host: srv.URL, Database: "*",
		Params: map[string]string{"api_key": "vault-ref-1"},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sess, err := database.ConnectProfile(ctx, p, func(ref string) (string, error) {
		if ref == "vault-ref-1" {
			return "kid:ksecret", nil
		}
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if err := sess.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	want := "ApiKey " + base64.StdEncoding.EncodeToString([]byte("kid:ksecret"))
	if gotAuth != want {
		t.Fatalf("Authorization = %q, want %q", gotAuth, want)
	}
	schemas, err := sess.Schemas(ctx)
	if err != nil || len(schemas) != 2 || schemas[0] != "logs-1" {
		t.Fatalf("schemas = %v, %v", schemas, err)
	}
}
