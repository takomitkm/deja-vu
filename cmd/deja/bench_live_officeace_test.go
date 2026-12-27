//go:build dejabench

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vshulcz/deja-vu/internal/sources"
)

// A catch-all for home directories in tests so no assertion depends on the
// developer's real profile: the caller sets HOME/USERPROFILE through
// hermeticEnv and each scenario adds only its own store.
func benchOfficeAceSignals() *benchHarnessSignals {
	return &benchHarnessSignals{
		catalog:    map[string]bool{},
		detected:   map[string]bool{},
		autoStates: map[string]string{},
		mcpStates:  map[string]string{},
		sessions:   map[string]int{},
	}
}

// Bench detection must see an OfficeAce store that lives only in the portable
// install's <install>/data tree or only in the legacy ~/.office-claw/data
// tree — the primary runtime/data default need not exist.
func TestBenchDetectsOfficeAceOutsideThePrimaryStore(t *testing.T) {
	t.Run("portable-only", func(t *testing.T) {
		tmp := hermeticEnv(t)
		t.Setenv("DEJA_OFFICEACE_ROOT", "")
		t.Setenv("OFFICE_CLAW_DATA_DIR", "")
		installData := filepath.Join(tmp, "PortableOfficeAce", "data")
		officeaceSyntheticShard(t, installData)
		t.Cleanup(sources.SetOfficeAceInstallDirForTest(func() string { return installData }))

		sig := benchOfficeAceSignals()
		detectLocalHarnessRoots(sig)
		if !sig.detected["officeace"] {
			t.Errorf("bench did not detect a portable-only OfficeAce store at %s (OfficeAceStoreDirs=%v)",
				installData, sources.OfficeAceStoreDirs())
		}
	})
	t.Run("legacy-only", func(t *testing.T) {
		hermeticEnv(t)
		t.Setenv("DEJA_OFFICEACE_ROOT", "")
		t.Setenv("OFFICE_CLAW_DATA_DIR", "")
		t.Cleanup(sources.SetOfficeAceInstallDirForTest(func() string { return "" }))
		legacyData := filepath.Join(os.Getenv("HOME"), ".office-claw", "data")
		officeaceSyntheticShard(t, legacyData)

		sig := benchOfficeAceSignals()
		detectLocalHarnessRoots(sig)
		if !sig.detected["officeace"] {
			t.Errorf("bench did not detect a legacy-only OfficeAce store at %s (OfficeAceStoreDirs=%v)",
				legacyData, sources.OfficeAceStoreDirs())
		}
	})
	t.Run("none-present", func(t *testing.T) {
		hermeticEnv(t)
		t.Setenv("DEJA_OFFICEACE_ROOT", "")
		t.Setenv("OFFICE_CLAW_DATA_DIR", "")
		t.Cleanup(sources.SetOfficeAceInstallDirForTest(func() string { return "" }))

		sig := benchOfficeAceSignals()
		detectLocalHarnessRoots(sig)
		if sig.detected["officeace"] {
			t.Errorf("bench detected OfficeAce with no store on disk (OfficeAceStoreDirs=%v)", sources.OfficeAceStoreDirs())
		}
	})
}
