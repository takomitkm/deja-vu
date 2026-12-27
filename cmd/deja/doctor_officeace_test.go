package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/sources"
)

// OfficeAce is a read-only harness whose store lives inside the portable
// install: doctor must find the same root and shard list as the source loader,
// and handoff must treat it as paste-only (there is no CLI to reopen a thread).
func TestDoctorAndHandoffKnowOfficeAce(t *testing.T) {
	hermeticEnv(t)
	data := filepath.Join(t.TempDir(), "officeace-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	t.Setenv("OFFICE_CLAW_DATA_DIR", "")

	if got := sources.OfficeAceDataDir(); got != data {
		t.Fatalf("OfficeAceDataDir = %q, want %q", got, data)
	}
	if !handoffPasteOnly["officeace"] {
		t.Fatal("officeace must be paste-only: the desktop app has no resume CLI")
	}
	if display := agentName("officeace"); display != "OfficeAce" {
		t.Fatalf("TUI label = %q, want OfficeAce", display)
	}

	// The doctor store check and sources row name the same root as the loader.
	found := false
	for _, c := range doctorStoreChecks() {
		if c.name == "officeace" && len(c.paths) > 0 && c.paths[0] == data {
			found = true
		}
	}
	if !found {
		t.Fatal("doctorStoreChecks has no officeace row pointing at the data root")
	}
}

// officeaceSyntheticShard writes one anonymous two-event turn into
// <data>/conversation-events/<thread>/1-2.json and returns the shard path.
func officeaceSyntheticShard(t *testing.T, data string) string {
	t.Helper()
	dir := filepath.Join(data, "conversation-events", "synthetic-thread-hash")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	events := []map[string]any{
		{"seq": 1, "turnId": "turn-1", "timestamp": 1790000001000, "kind": "turn.started",
			"payload": map[string]any{"content": "synthetic officeace question"}},
		{"seq": 2, "turnId": "turn-1", "timestamp": 1790000002000, "kind": "agent.message",
			"payload": map[string]any{"type": "text", "origin": "stream", "content": "synthetic officeace answer"}},
	}
	raw, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	shard := filepath.Join(dir, "1-2.json")
	if err := os.WriteFile(shard, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return shard
}

// assertOfficeAceStoreSeen drives the doctor JSON check, the doctor text row
// and the sources row over a store that exists at `data`, and fails unless all
// three name and count it.
func assertOfficeAceStoreSeen(t *testing.T, data string) {
	t.Helper()
	if !slices.Contains(sources.OfficeAceStoreDirs(), data) {
		t.Errorf("OfficeAceStoreDirs = %v, want it to include %s", sources.OfficeAceStoreDirs(), data)
	}

	var check doctorStoreCheck
	for _, c := range doctorStoreChecks() {
		if c.name == "officeace" {
			check = c
		}
	}
	if check.name == "" {
		t.Fatal("doctorStoreChecks has no officeace row")
	}
	pathFound := false
	for _, p := range check.paths {
		if p == data {
			pathFound = true
		}
	}
	if !pathFound {
		t.Errorf("doctorStoreChecks officeace paths = %v, want it to name %s", check.paths, data)
	}
	if len(check.files) == 0 {
		t.Error("doctorStoreChecks officeace files = 0, want the discovered shard")
	}
	store, _ := inspectDoctorStore(check)
	if store.State != "ok" {
		t.Errorf("doctor store state = %q, want ok (paths=%v files=%d)", store.State, store.Paths, store.Files)
	}

	var out bytes.Buffer
	doctorHarnesses(&out, t.TempDir())
	if row := harnessRow(t, out.String(), "officeace"); !strings.Contains(row, "found") {
		t.Errorf("doctor row = %q, want found for a store discovered outside the primary default", row)
	}

	sourcesDir := t.TempDir()
	rowFound := false
	for _, r := range collectDoctorSources(sourcesDir) {
		if r.Name != "officeace" {
			continue
		}
		rowFound = true
		if r.Sessions != 1 {
			t.Errorf("sources row officeace sessions = %d, want 1\n%s", r.Sessions, r.tsvLine)
		}
		if !r.active {
			t.Errorf("sources row officeace not active: %s", r.tsvLine)
		}
	}
	if !rowFound {
		t.Error("collectDoctorSources has no officeace row")
	}
}

// A machine with no store at the home default (neither runtime/data nor the
// legacy tree) and only a portable install's <install>/data tree must still be
// seen by the doctor check, the doctor text row and `deja sources`.
func TestDoctorKnowsPortableOnlyOfficeAceStore(t *testing.T) {
	tmp := hermeticEnv(t)
	t.Setenv("DEJA_OFFICEACE_ROOT", "")
	t.Setenv("OFFICE_CLAW_DATA_DIR", "")
	installData := filepath.Join(tmp, "PortableOfficeAce", "data")
	officeaceSyntheticShard(t, installData)
	t.Cleanup(sources.SetOfficeAceInstallDirForTest(func() string { return installData }))

	if primary := sources.OfficeAceDataDir(); doctorExists(primary) {
		t.Fatalf("test setup: primary data dir %s exists", primary)
	}
	assertOfficeAceStoreSeen(t, installData)
}

// The older ~/.office-claw/data tree, with no runtime/data directory beside it,
// is a secondary root: doctor must report the store there as found.
func TestDoctorKnowsLegacyOnlyOfficeAceStore(t *testing.T) {
	hermeticEnv(t)
	t.Setenv("DEJA_OFFICEACE_ROOT", "")
	t.Setenv("OFFICE_CLAW_DATA_DIR", "")
	t.Cleanup(sources.SetOfficeAceInstallDirForTest(func() string { return "" }))
	home := os.Getenv("HOME")
	legacyData := filepath.Join(home, ".office-claw", "data")
	officeaceSyntheticShard(t, legacyData)

	if primary := sources.OfficeAceDataDir(); doctorExists(primary) {
		t.Fatalf("test setup: primary data dir %s exists", primary)
	}
	assertOfficeAceStoreSeen(t, legacyData)
}
