package index

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestJoyClawSessionIsIndexedFromTheRegistry checks step 3 of "Add a new
// harness": internal/index discovers JoyClaw from sources.Registry(), so a
// synthetic pi-family v3 transcript under state/agents lands in the index
// without any index-side wiring.
func TestJoyClawSessionIsIndexedFromTheRegistry(t *testing.T) {
	tmp := parityEnv(t, nil)
	root := filepath.Join(tmp, "joyclaw-agents")
	t.Setenv("DEJA_JOYCLAW_ROOT", root)
	const id = "joyclaw-synthetic-e2e"
	path := filepath.Join(root, "main", "sessions", id+".jsonl")
	body := strings.Join([]string{
		`{"type":"session","version":3,"id":"` + id + `","timestamp":"2026-12-27T10:00:00Z","cwd":"/workspace/joyclaw-demo"}`,
		`{"type":"session_info","id":"si1","parentId":null,"timestamp":"2026-12-27T10:00:01Z","name":"Synthetic index title"}`,
		`{"type":"message","id":"u1","parentId":null,"timestamp":"2026-12-27T10:00:01Z","message":{"role":"user","content":[{"type":"text","text":"synthetic joyclaw recall needle"}]}}`,
		`{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-12-27T10:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"synthetic joyclaw recall answer"}]}}`,
	}, "\n") + "\n"
	parityWrite(t, path, body, false)
	indexDir := filepath.Join(tmp, "joyclaw-index")
	parityPass(t, indexDir, false)

	meta, ok := metaByKey(t, indexDir)["joyclaw:"+id]
	if !ok {
		t.Fatalf("indexed metadata missing joyclaw:%s: %v", id, metaByKey(t, indexDir))
	}
	if meta.Path != path {
		t.Fatalf("indexed path = %q, want %q", meta.Path, path)
	}
	// Positive counterpart to the negative guards in sources
	// TestJoyClawSyntheticSourceVsTranslatedFields ("the title index is not
	// consumed"): the row title is not blank — sessionRowTitle derives it
	// from the first user message at index time. A guard test (it passes on
	// HEAD and before it): it fails if the pi reader starts promoting
	// sessions.json displayName or session_info name into session.Title,
	// because sessionRowTitle then takes that value over the derived one.
	if want := "synthetic joyclaw recall needle"; meta.Title != want {
		t.Errorf("indexed title = %q, want the derived first user message %q", meta.Title, want)
	}
	if meta.AgentTitle {
		t.Errorf("indexed AgentTitle = true, want false: the session has a user turn")
	}
}
