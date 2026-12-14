package ratelimit

import (
	"testing"
	"time"
)

func TestMemoryAllow(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m := NewMemory(Rule{Max: 3, Window: time.Minute}).WithClock(func() time.Time { return now })

	for i := 1; i <= 3; i++ {
		if !m.Allow("ip:1") {
			t.Fatalf("attempt %d should be allowed", i)
		}
	}
	if m.Allow("ip:1") {
		t.Fatal("4th attempt in window must be blocked")
	}
	if !m.Allow("ip:2") {
		t.Fatal("other keys are independent")
	}
	now = now.Add(time.Minute)
	if !m.Allow("ip:1") {
		t.Fatal("new window must allow again")
	}
	m.Reset("ip:1")
	for i := 0; i < 3; i++ {
		if !m.Allow("ip:1") {
			t.Fatal("reset must clear the counter")
		}
	}
}

func TestMemoryDisabled(t *testing.T) {
	t.Parallel()
	m := NewMemory(Rule{})
	for i := 0; i < 100; i++ {
		if !m.Allow("k") {
			t.Fatal("Max=0 disables limiting")
		}
	}
}
