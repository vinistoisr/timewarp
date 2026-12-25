package inactivity

import (
	"testing"
	"time"
)

func TestSinceTick(t *testing.T) {
	const wrap = uint64(1) << 32 // 49.7 days in milliseconds
	cases := []struct {
		name string
		now  uint64
		tick uint32
		want time.Duration
	}{
		{"recent boot", 10_000, 4_000, 6 * time.Second},
		{"up more than 49.7 days", wrap + 10_000, 4_000, 6 * time.Second},
		{"up more than 99 days", 2*wrap + 10_000, 4_000, 6 * time.Second},
		{"input just before the counter restarted", wrap + 1_000, uint32(wrap - 2_000), 3 * time.Second},
	}
	for _, c := range cases {
		if got := sinceTick(c.now, c.tick); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
