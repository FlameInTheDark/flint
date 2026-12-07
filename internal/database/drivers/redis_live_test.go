package drivers

import (
	"context"
	"os"
	"testing"

	"github.com/FlameInTheDark/flint/internal/database"
)

func TestLiveRedisDump(t *testing.T) {
	if os.Getenv("FLINT_LIVE_REDIS") == "" {
		t.Skip("set FLINT_LIVE_REDIS=1 to probe a live server")
	}
	ctx := context.Background()
	p := database.Profile{ID: "live", Name: "live", Engine: "redis", Host: "127.0.0.1", Port: 6379}
	sess, err := connectRedis(ctx, p, func(string) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	kv, ok := sess.(database.KeyValueSession)
	if !ok {
		t.Fatal("session does not implement KeyValueSession")
	}
	schemas, err := sess.Schemas(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("schemas=%v", schemas)
	trunc := func(s string) string {
		if len(s) > 60 {
			return s[:60] + "…"
		}
		return s
	}
	for _, sch := range schemas {
		info, err := sess.Schema(ctx, sch)
		if err != nil {
			t.Logf("db %s schema err=%v", sch, err)
			continue
		}
		t.Logf("db %s: %d keys", sch, len(info.Tables))
		for _, tb := range info.Tables {
			d, err := kv.KeyDetail(ctx, sch, tb.Name)
			if err != nil {
				t.Logf("  %q kind=%s err=%v", tb.Name, tb.Kind, err)
				continue
			}
			t.Logf("  %q tree(kind=%s ttl=%d) detail(type=%s ttl=%d size=%d count=%d str=%q pairs=%v elems=%d stream=%d)",
				tb.Name, tb.Kind, tb.TTL, d.Type, d.TTL, d.Size, d.Count, trunc(d.Str), d.Pairs, len(d.Elems), len(d.Stream))
		}
	}

	// Write round-trip on scratch keys (deleted afterwards).
	exec := func(cmd string) {
		t.Helper()
		if _, err := sess.Exec(ctx, cmd); err != nil {
			t.Fatalf("exec %q: %v", cmd, err)
		}
	}
	scratch := "__flint_debug__:probe"
	exec(`SET ` + scratch + ` "{\"a\":1}"`)
	exec(`HSET ` + scratch + `:h f1 v1`)
	exec(`RPUSH ` + scratch + `:l a b`)
	exec(`ZADD ` + scratch + `:z 1.5 m1`)
	exec(`XADD ` + scratch + `:s * f v`)
	for _, k := range []string{scratch, scratch + ":h", scratch + ":l", scratch + ":z", scratch + ":s"} {
		d, err := kv.KeyDetail(ctx, "0", k)
		if err != nil {
			t.Errorf("KeyDetail %q: %v", k, err)
			continue
		}
		t.Logf("scratch %q: type=%s ttl=%d size=%d count=%d str=%q pairs=%v elems=%v stream=%v",
			k, d.Type, d.TTL, d.Size, d.Count, trunc(d.Str), d.Pairs, d.Elems, d.Stream)
		if d.TTL == 0 {
			t.Errorf("%s TTL=0 (sentinel bug: no-expiry collapsed to 0)", k)
		}
		if d.TTL != -1 {
			t.Errorf("%s TTL=%d, want -1 (no expiry)", k, d.TTL)
		}
	}
	exec("DEL " + scratch + " " + scratch + ":h " + scratch + ":l " + scratch + ":z " + scratch + ":s")
}
