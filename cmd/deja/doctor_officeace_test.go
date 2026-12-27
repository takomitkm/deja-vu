package main

import (
	"path/filepath"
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
