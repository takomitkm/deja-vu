package index

import (
	"strings"
	"testing"
)

// B-fix round (2026-12-29): AutoClaw's bounded metadata read stops at session
// metadata rows, so its skip count has to be named in sessions. "1 line
// skipped" on a SQLite store sends the reader hunting for a line the store has
// no notion of — the same reason zed skips are named as threads (#4341).
func TestAutoClawSkipsAreNamedAsSessions(t *testing.T) {
	if got := harnessNarration("autoclaw", nil, "", 1, 0); !strings.Contains(got, "1 session skipped") {
		t.Errorf("got %q", got)
	}
	if got := nothingReadableNarration("autoclaw", 2, 0); !strings.Contains(got, "2 sessions could not be read") {
		t.Errorf("got %q", got)
	}
	// The default noun for a JSONL store must not regress.
	if got := harnessNarration("claude", nil, "", 1, 0); !strings.Contains(got, "1 line skipped") {
		t.Errorf("a JSONL store lost its unit: %q", got)
	}
}
