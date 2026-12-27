package index

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// OfficeAce's index integration: the registry discovers its sharded event
// directories, incremental parseChangedFile reads the whole session directory
// so a change to any shard folds every event in seq order, and the index can
// search the resulting conversation.
func TestOfficeAceDiscoveryAndIndexIntegration(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	data := filepath.Join(root, "officeace-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	t.Setenv("OFFICE_CLAW_DATA_DIR", "")

	dir := filepath.Join(data, "conversation-events", "synthetic-hash")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "thread.json"),
		[]byte(`{"threadId":"thread_officeace_synthetic"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	write := func(name, evs string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(evs), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	shard := write("1-3.json", `[
		{"seq":1,"turnId":"turn-1","timestamp":1790000001000,"kind":"turn.started","payload":{"content":"synthetic officeace query"}},
		{"seq":2,"turnId":"turn-1","timestamp":1790000002000,"kind":"agent.message","payload":{"type":"text","origin":"stream","content":"synthetic officeace "}},
		{"seq":3,"turnId":"turn-1","timestamp":1790000003000,"kind":"agent.message","payload":{"type":"text","origin":"stream","content":"answer"}}
	]`)
	files := sources.OfficeAceEventFiles()
	if len(files) != 1 || files[0] != shard {
		t.Fatalf("OfficeAceEventFiles = %v, want [%s]", files, shard)
	}
	ss, err := parseChangedFile("officeace", shard, FileState{})
	if err != nil || len(ss) != 1 {
		t.Fatalf("parseChangedFile = %v, %d sessions", err, len(ss))
	}
	if got := strings.Join(officeaceTexts(ss[0]), "|"); got != "synthetic officeace query|synthetic officeace answer" {
		t.Fatalf("messages = %q", got)
	}
	// Adding a second shard changes the store; incremental parse reads the
	// whole directory and sees the appended thinking and tool output.
	write("4-6.json", `[
		{"seq":4,"turnId":"turn-1","timestamp":1790000004000,"kind":"agent.message","payload":{"type":"system_info","content":"{\"type\":\"thinking\",\"text\":\"synthetic reasoning\",\"mergeStrategy\":\"append\"}"}},
		{"seq":5,"turnId":"turn-1","timestamp":1790000005000,"kind":"agent.message","payload":{"type":"tool_use","toolCallId":"c1","toolName":"bash"}},
		{"seq":6,"turnId":"turn-1","timestamp":1790000006000,"kind":"agent.message","payload":{"type":"tool_result","toolCallId":"c1","content":"synthetic tool output"}}
	]`)
	ss, err = parseChangedFile("officeace", shard, FileState{})
	if err != nil || len(ss) != 1 {
		t.Fatalf("incremental parseChangedFile = %v, %d sessions", err, len(ss))
	}
	got := strings.Join(officeaceTexts(ss[0]), "|")
	for _, want := range []string{"synthetic officeace answer", "synthetic reasoning", "synthetic tool output"} {
		if !strings.Contains(got, want) {
			t.Errorf("incremental parse lost %q in %q", want, got)
		}
	}
}

func officeaceTexts(s model.Session) []string {
	out := make([]string, 0, len(s.Messages))
	for _, m := range s.Messages {
		out = append(out, m.Text)
	}
	return out
}
