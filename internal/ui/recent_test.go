package ui

import (
	"slices"
	"testing"

	"fyne.io/fyne/v2/test"

	"github.com/heyjdp/vlt/internal/store"
)

// committedIn commits each location in turn, as unlocking each would, and
// returns the settings as the next launch loads them, at the last one.
func committedIn(t *testing.T, texts ...string) *Settings {
	t.Helper()
	a := test.NewTempApp(t)
	s := restart(a.Preferences())
	for _, text := range texts {
		s.ProposeVault(location(t, text))
		s.CommitVault()
	}
	return restart(a.Preferences())
}

func locations(t *testing.T, texts ...string) []store.Location {
	t.Helper()
	var out []store.Location
	for _, text := range texts {
		out = append(out, location(t, text))
	}
	return out
}

// The recent vaults are the three opened before the current one, most
// recent first; older ones fall off the list.
func TestSettings_RecentVaultsAreTheLastThreeOthers(t *testing.T) {
	s := committedIn(t, "/a", "me@nas:/srv/b", "/c", "/d", "/e")

	if s.Vault() != location(t, "/e") {
		t.Fatalf("Vault() = %v, want /e", s.Vault())
	}
	if got, want := s.RecentVaults(), locations(t, "/d", "/c", "me@nas:/srv/b"); !slices.Equal(got, want) {
		t.Fatalf("RecentVaults() = %v, want %v", got, want)
	}
}

// Opening a vault again moves it to the front instead of listing it twice,
// even written another way.
func TestSettings_ReopeningAVaultMovesItToTheFront(t *testing.T) {
	s := committedIn(t, "me@nas:/srv/b", "/c", "ssh://me@nas/srv/b", "/d")

	if got, want := s.RecentVaults(), locations(t, "me@nas:/srv/b", "/c"); !slices.Equal(got, want) {
		t.Fatalf("RecentVaults() = %v, want %v", got, want)
	}
}

// A location proposed but never opened (a typo, a server that has moved)
// is not remembered, and while it is shown, every recent vault is offered.
func TestSettings_AProposedLocationIsNotRemembered(t *testing.T) {
	s := committedIn(t, "/a", "nas:/old")
	s.ProposeVault(location(t, "nas:/typo"))

	if got, want := s.RecentVaults(), locations(t, "nas:/old", "/a"); !slices.Equal(got, want) {
		t.Fatalf("RecentVaults() = %v, want %v", got, want)
	}
}

// A vault saved by a version without the list is its first entry.
func TestSettings_TheSavedLocationStartsTheList(t *testing.T) {
	a := test.NewTempApp(t)
	a.Preferences().SetString(prefVaultDir, "me@nas:/srv/vault")
	s := restart(a.Preferences())
	s.ProposeVault(location(t, "/elsewhere"))

	if got, want := s.RecentVaults(), locations(t, "me@nas:/srv/vault"); !slices.Equal(got, want) {
		t.Fatalf("RecentVaults() = %v, want %v", got, want)
	}
}

// Entries that no longer parse are skipped.
func TestSettings_UnparsableRecentVaultsAreSkipped(t *testing.T) {
	a := test.NewTempApp(t)
	a.Preferences().SetStringList(prefRecentVaults, []string{"nas:", "/a", "", "/b"})
	s := restart(a.Preferences())

	if got, want := s.RecentVaults(), locations(t, "/a", "/b"); !slices.Equal(got, want) {
		t.Fatalf("RecentVaults() = %v, want %v", got, want)
	}
}

// While VLT_VAULT_DIR fixes the location, no other vault is offered, and
// opening it doesn't add it to the list.
func TestSettings_NoRecentVaultsWhileTheEnvironmentFixesTheLocation(t *testing.T) {
	a := test.NewTempApp(t)
	a.Preferences().SetStringList(prefRecentVaults, []string{"/a"})
	s := LoadSettings(a.Preferences(), env(map[string]string{envVaultDir: "/fixed"}), "/default", quietLog())
	s.CommitVault()

	if got := s.RecentVaults(); len(got) != 0 {
		t.Fatalf("RecentVaults() = %v, want none", got)
	}
	if got := a.Preferences().StringList(prefRecentVaults); !slices.Equal(got, []string{"/a"}) {
		t.Fatalf("saved list = %v, want it unchanged", got)
	}
}
