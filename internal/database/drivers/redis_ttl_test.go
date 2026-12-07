package drivers

import (
	"testing"
	"time"
)

// go-redis stores the -1 (no expiry) and -2 (missing) TTL replies as
// raw nanosecond durations (-1ns/-2ns), not seconds; the conversion
// must preserve those sentinels instead of collapsing them to 0
// ("expires in <1s" for persistent keys).
func TestRedisTTLSeconds(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want int64
	}{
		{-1, -1},
		{-2, -2},
		{0, 0},
		{90 * time.Second, 90},
		{1500 * time.Millisecond, 1},
		{2 * time.Hour, 7200},
	}
	for _, tc := range cases {
		if got := redisTTLSeconds(tc.in); got != tc.want {
			t.Errorf("redisTTLSeconds(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
