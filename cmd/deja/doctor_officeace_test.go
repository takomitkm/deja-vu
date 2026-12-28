package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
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
// <data>/conversation-events/<thread>/1-2.json.
func officeaceSyntheticShard(t *testing.T, data string) {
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

// officeAceUnreadableProbe writes one readable shard under `data` and a second,
// shardless directory inside the same data root, then locks that directory. The
// locked directory is what the row must name: an unreadable secondary root is a
// store deja silently loses, and only the `roots` column reaches it.
func officeAceUnreadableProbe(t *testing.T, data string) string {
	t.Helper()
	officeaceSyntheticShard(t, data)
	locked := filepath.Join(data, "zzz-locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(locked, 0o755); err != nil {
			t.Errorf("restore mode on %s: %v", locked, err)
		}
	})
	// A run where the mode does not deny reads cannot show the fault, so it
	// says so instead of passing: asserting on a Note that no permission could
	// ever have produced is a false green.
	if _, err := os.ReadDir(locked); !errors.Is(err, fs.ErrPermission) {
		t.Skipf("reading a 0o000 directory is not denied here (err = %v)", err)
	}
	return locked
}

func officeAceSourcesRow(t *testing.T) (doctorSourceRow, bool) {
	t.Helper()
	for _, r := range collectDoctorSources(t.TempDir()) {
		if r.Name == "officeace" {
			return r, true
		}
	}
	return doctorSourceRow{}, false
}

// The store roots in the `roots` column are what doctor's permission walk
// reads, so a secondary root that refuses to be opened has to surface in the
// row's note. Reverting that column to the single primary data directory keeps
// every other OfficeAce assertion green — the sessions count and the store
// state both come from the file list, and `Location` is overwritten by
// commonDir — so this is the assertion that pins the multi-root value. Portable
// and legacy are each exercised because the two secondary roots are added by
// different candidates in OfficeAceEventRoots.
func TestDoctorNamesAnUnreadableSecondaryOfficeAceRoot(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions do not deny reads here")
	}

	t.Run("portable-only", func(t *testing.T) {
		tmp := hermeticEnv(t)
		t.Setenv("DEJA_OFFICEACE_ROOT", "")
		t.Setenv("OFFICE_CLAW_DATA_DIR", "")
		installData := filepath.Join(tmp, "PortableOfficeAce", "data")
		locked := officeAceUnreadableProbe(t, installData)
		t.Cleanup(sources.SetOfficeAceInstallDirForTest(func() string { return installData }))
		if primary := sources.OfficeAceDataDir(); doctorExists(primary) {
			t.Fatalf("test setup: primary data dir %s exists", primary)
		}

		row, found := officeAceSourcesRow(t)
		if !found {
			t.Fatal("collectDoctorSources has no officeace row")
		}
		if !strings.Contains(row.Note, "permission denied on "+locked) {
			t.Errorf("sources row officeace note = %q, want the denied portable root %s\n%s", row.Note, locked, row.tsvLine)
		}
		if row.Sessions != 1 {
			t.Errorf("sources row officeace sessions = %d, want the readable shard still counted\n%s", row.Sessions, row.tsvLine)
		}
	})

	t.Run("legacy-only", func(t *testing.T) {
		hermeticEnv(t)
		t.Setenv("DEJA_OFFICEACE_ROOT", "")
		t.Setenv("OFFICE_CLAW_DATA_DIR", "")
		t.Cleanup(sources.SetOfficeAceInstallDirForTest(func() string { return "" }))
		home := os.Getenv("HOME")
		legacyData := filepath.Join(home, ".office-claw", "data")
		locked := officeAceUnreadableProbe(t, legacyData)
		if primary := sources.OfficeAceDataDir(); doctorExists(primary) {
			t.Fatalf("test setup: primary data dir %s exists", primary)
		}

		row, found := officeAceSourcesRow(t)
		if !found {
			t.Fatal("collectDoctorSources has no officeace row")
		}
		if !strings.Contains(row.Note, "permission denied on "+locked) {
			t.Errorf("sources row officeace note = %q, want the denied legacy root %s\n%s", row.Note, locked, row.tsvLine)
		}
		if row.Sessions != 1 {
			t.Errorf("sources row officeace sessions = %d, want the readable shard still counted\n%s", row.Sessions, row.tsvLine)
		}
	})
}

// The store's own bookkeeping beside the shards — each thread's thread.json
// and the app's cutover files — is placed as sidecars, so doctor's row does
// not report files deja reads correctly as transcripts it could not read.
func TestDoctorPlacesOfficeAceSidecars(t *testing.T) {
	hermeticEnv(t)
	t.Setenv("DEJA_OFFICEACE_ROOT", "")
	t.Setenv("OFFICE_CLAW_DATA_DIR", "")
	t.Cleanup(sources.SetOfficeAceInstallDirForTest(func() string { return "" }))
	data := filepath.Join(os.Getenv("HOME"), ".office-claw", "runtime", "data")
	officeaceSyntheticShard(t, data)
	threadDir := filepath.Join(data, "conversation-events", "synthetic-thread-hash")
	if err := os.WriteFile(filepath.Join(threadDir, "thread.json"),
		[]byte(`{"threadId":"thread_officeace_synthetic"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(data, "redis-cutover"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "redis-cutover", "manifest.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	doctorHarnesses(&out, t.TempDir())
	row := harnessRow(t, out.String(), "officeace")
	if !strings.Contains(row, "found") {
		t.Errorf("doctor row = %q, want found", row)
	}
	if strings.Contains(row, "not recognised") {
		t.Errorf("doctor row = %q, want the thread.json and cutover files placed as sidecars", row)
	}
}

// Placing bookkeeping must not silence the count it exists to clean: with the
// known thread.json and cutover manifest beside the shard AND one unknown
// .json in the thread directory and one in redis-cutover, the row still names
// exactly those two as not recognised here.
func TestDoctorStillCountsUnknownFilesBesideOfficeAceSidecars(t *testing.T) {
	hermeticEnv(t)
	t.Setenv("DEJA_OFFICEACE_ROOT", "")
	t.Setenv("OFFICE_CLAW_DATA_DIR", "")
	t.Cleanup(sources.SetOfficeAceInstallDirForTest(func() string { return "" }))
	data := filepath.Join(os.Getenv("HOME"), ".office-claw", "runtime", "data")
	officeaceSyntheticShard(t, data)
	threadDir := filepath.Join(data, "conversation-events", "synthetic-thread-hash")
	if err := os.WriteFile(filepath.Join(threadDir, "thread.json"),
		[]byte(`{"threadId":"thread_officeace_synthetic"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(data, "redis-cutover"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "redis-cutover", "manifest.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(threadDir, "stray.json"),
		[]byte(`{"note":"unknown file in a thread dir"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "redis-cutover", "mystery.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	doctorHarnesses(&out, t.TempDir())
	row := harnessRow(t, out.String(), "officeace")
	if !strings.Contains(row, "found") {
		t.Fatalf("doctor row = %q, want found", row)
	}
	if !strings.Contains(row, "2 not recognised here") {
		t.Errorf("doctor row = %q, want the stray.json and mystery.json counted, not the placed thread.json and manifest", row)
	}
}
