package ui

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

// The case that asked for it: the server moved to another address. The
// error screen's box holds the location, to correct and open.
func TestApp_AServerThatMovedIsCorrectedOnTheErrorScreen(t *testing.T) {
	fakeSSH(t)
	r := newAppRig(t, atLocation("me@10.20.20.101:/srv/vault"))
	if r.shownScreen() != screenVaultError {
		t.Fatalf("expected the error screen, got %v", r.shownScreen())
	}
	if got := r.picker().entry.Text; got != "me@10.20.20.101:/srv/vault" {
		t.Fatalf("the location box holds %q, want the location to correct", got)
	}

	r.openTyped("me@10.20.20.109:/srv/vault")

	if got := r.settings.Vault().String(); got != "me@10.20.20.109:/srv/vault" {
		t.Fatalf("location = %q", got)
	}
	if r.shownScreen() != screenVaultError || r.picker().entry.Text != "me@10.20.20.109:/srv/vault" {
		t.Fatalf("expected the error screen for the new address (the fake ssh reaches nothing), got %v", r.shownScreen())
	}
	// Nothing opened there, so nothing is remembered.
	if saved := r.prefs().StringList(prefRecentVaults); len(saved) != 0 {
		t.Fatalf("recent vaults saved %v; a location is remembered only once a vault opens there", saved)
	}
}

// Enter in the box opens it, as Open does.
func TestApp_EnterInTheLocationBoxOpensIt(t *testing.T) {
	r := newAppRig(t)
	folder := t.TempDir()
	p := r.picker()
	test.Type(p.entry, folder)

	p.entry.TypedKey(&fyne.KeyEvent{Name: fyne.KeyReturn})

	if r.settings.Vault() != localAt(folder) || r.shownScreen() != screenCreate {
		t.Fatalf("expected the create screen for %s, got %v at %v", folder, r.shownScreen(), r.settings.Vault())
	}
}

// The drop-down lists the recent vaults, the most recent first. Choosing
// one only fills the box; Open opens it. Once it is unlocked, the vault
// left is first in the list.
func TestApp_ARecentVaultIsChosenThenOpened(t *testing.T) {
	other := filepath.Join(t.TempDir(), "other")
	newVaultWith(t, other)
	r := newAppRig(t, withSettings(withRecentVaults("me@nas:/srv/vault", other)))
	first := r.settings.Vault()
	r.unlock()
	r.lock()

	if got, want := r.recentOffered(), []string{"me@nas:/srv/vault", other}; !slices.Equal(got, want) {
		t.Fatalf("the drop-down lists %v, want %v", got, want)
	}
	r.chooseRecent(1)
	if r.picker().entry.Text != other || r.settings.Vault() != first {
		t.Fatalf("choosing should only fill the box: box %q, location %v", r.picker().entry.Text, r.settings.Vault())
	}
	test.Tap(r.picker().open)
	if r.settings.Vault() != localAt(other) || r.shownScreen() != screenUnlock {
		t.Fatalf("expected the unlock screen for %s, got %v at %v", other, r.shownScreen(), r.settings.Vault())
	}

	r.unlock()
	r.lock()
	if got := r.recentOffered(); len(got) == 0 || got[0] != first.String() {
		t.Fatalf("the drop-down lists %v, want %v first", got, first)
	}
}

// Without recent vaults the box is a plain one, with no empty drop-down.
func TestApp_NoDropDownWithoutRecentVaults(t *testing.T) {
	r := newAppRig(t)
	if p := r.picker(); p.recent != nil {
		t.Fatal("there are no recent vaults; the box should have no drop-down")
	}
}

// Browsing fills the box; Open opens it. A folder without a vault shows
// the create screen, as a server location without one does.
func TestApp_BrowsingFillsTheLocationBox(t *testing.T) {
	r := newAppRig(t)
	folder := t.TempDir()
	uri, err := storage.ListerForURI(storage.NewFileURI(folder))
	if err != nil {
		t.Fatal(err)
	}
	if got := r.picker().entry.Text; got != "" {
		t.Fatalf("the unlock screen names the vault; the box should start empty, holds %q", got)
	}

	test.Tap(r.picker().browse)
	r.pick.answerFolder(t, uri, nil)
	if got := r.picker().entry.Text; got != folder {
		t.Fatalf("the location box holds %q, want %q", got, folder)
	}
	if r.settings.Vault() == localAt(folder) {
		t.Fatal("browsing must only fill the box; Open opens it")
	}
	test.Tap(r.picker().open)

	if r.settings.Vault() != localAt(folder) || r.shownScreen() != screenCreate {
		t.Fatalf("expected the create screen for %s, got %v at %v", folder, r.shownScreen(), r.settings.Vault())
	}
}

// A folder typed with ~ is in the home folder, and the same folder typed
// two ways is one location.
func TestApp_ATypedFolderIsAFullCleanPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	r := newAppRig(t)

	r.openTyped("~/vaults/./work/")

	want := localAt(filepath.Join(home, "vaults", "work"))
	if r.settings.Vault() != want {
		t.Fatalf("location = %v, want %v", r.settings.Vault(), want)
	}

	r.openTyped(home + filepath.FromSlash("/vaults/./work//"))
	if r.settings.Vault() != want {
		t.Fatalf("location = %v, want %v", r.settings.Vault(), want)
	}
}

// A location that can't be used is refused with the reason, and nothing
// changes.
func TestApp_ABadLocationIsRefusedWithTheReason(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"no folder on the server", "nas:", "Invalid vault location: \"nas:\" names no folder on the server"},
		{"empty", "   ", "Enter a folder, or user@host:/path on an SSH server"},
		{"relative folder", "vault", "Enter the folder's full path, such as ~/vault"},
		{"another user's home", "~bob/vault", "Enter the folder's full path, such as ~/vault"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAppRig(t)
			before := r.settings.Vault()

			r.openTyped(tc.text)

			if !visibleText(r.window.Content(), tc.want) {
				t.Errorf("the screen should say %q", tc.want)
			}
			if r.settings.Vault() != before || r.shownScreen() != screenUnlock {
				t.Fatalf("the location changed to %v", r.settings.Vault())
			}
		})
	}
}

// Every start screen offers another vault, with its recent vaults; the
// create screen's own Open Existing Vault… browses, so its box has no
// folder button. None does while VLT_VAULT_DIR fixes the location.
func TestApp_EveryStartScreenOffersAnotherVault(t *testing.T) {
	recent := withSettings(withRecentVaults("/elsewhere"))
	for _, tc := range []struct {
		name   string
		opts   []rigOption
		browse bool
	}{
		{"unlock", []rigOption{recent}, true},
		{"create", []rigOption{withoutVault(), recent}, false},
		{"error", []rigOption{atLocation("nas:/srv/vault"), recent}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "error" {
				fakeSSH(t) // an unreachable server; skips on Windows
			}
			r := newAppRig(t, tc.opts...)
			p := r.picker()
			if p.recent == nil {
				t.Errorf("the %v screen should offer the recent vaults", r.shownScreen())
			}
			if (p.browse != nil) != tc.browse {
				t.Errorf("the %v screen's folder button: shown %v, want %v", r.shownScreen(), p.browse != nil, tc.browse)
			}

			fixed := newAppRig(t, append(tc.opts, withSettings(vaultFromEnv))...)
			if findShown(fixed.window.Content(), func(o fyne.CanvasObject) bool {
				e, ok := o.(*widget.Entry)
				s, sok := o.(*widget.SelectEntry)
				return (ok && e.PlaceHolder == pickerPlaceholder) || (sok && s.PlaceHolder == pickerPlaceholder)
			}) != nil {
				t.Fatalf("VLT_VAULT_DIR fixes the location; the %v screen must not offer another", fixed.shownScreen())
			}
		})
	}
}

// While a vault is unlocked or created, the box and its buttons are
// disabled with the rest of the screen, and enabled again after.
func TestApp_TheLocationBoxWaitsForAnUnlockOrCreate(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts []rigOption
		act  func(r *appRig)
		// after checks the screen once the work is done.
		after func(t *testing.T, r *appRig)
	}{
		{"unlock", nil, func(r *appRig) { r.unlockWith("wrong passphrase") }, func(t *testing.T, r *appRig) {
			if !r.usable() {
				t.Fatal("after a wrong passphrase, every input should be enabled again")
			}
		}},
		{"create", []rigOption{withoutVault()}, func(r *appRig) { r.createConfirming(testPassphrase) }, func(t *testing.T, r *appRig) {
			if r.shownScreen() != screenMain {
				t.Fatalf("expected the new vault's main view, got %v", r.shownScreen())
			}
			r.lock()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAppRig(t, append(tc.opts, withQueuedRunner(), withSettings(withRecentVaults("/elsewhere")))...)
			if !r.usable() {
				t.Fatal("the screen should start usable")
			}
			tc.act(r)
			if !r.busy() {
				t.Fatal("every input, the location box among them, should be disabled while busy")
			}
			r.flush()
			tc.after(t, r)
		})
	}
}

// The folder in the box doesn't need to exist: the create screen says
// there is no vault there yet.
func TestApp_AMissingFolderShowsTheCreateScreen(t *testing.T) {
	r := newAppRig(t)
	missing := filepath.Join(t.TempDir(), "new")
	r.openTyped(missing)
	if r.shownScreen() != screenCreate {
		t.Fatalf("expected the create screen, got %v", r.shownScreen())
	}
	if _, err := os.Stat(missing); err == nil {
		t.Fatal("nothing should be created before a passphrase is confirmed")
	}
}

// ~ alone is the home folder, and ~\vault is in it on Windows, where \
// separates folders.
func TestApp_TildeAloneIsTheHomeFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	r := newAppRig(t)

	r.openTyped("~")
	if r.settings.Vault() != localAt(home) {
		t.Fatalf("location = %v, want %s", r.settings.Vault(), home)
	}
	if runtime.GOOS == "windows" {
		r.openTyped(`~\vault`)
		if want := localAt(filepath.Join(home, "vault")); r.settings.Vault() != want {
			t.Fatalf("location = %v, want %v", r.settings.Vault(), want)
		}
	}
}

// Without a home folder, ~ can't be used, and the screen says why.
func TestApp_TildeWithoutAHomeFolderIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "plan9" {
		t.Skip("os.UserHomeDir reads HOME only on Unix")
	}
	r := newAppRig(t)
	before := r.settings.Vault()
	t.Setenv("HOME", "")

	r.openTyped("~/vault")

	if !visibleText(r.window.Content(), "Couldn't find your home folder") || r.settings.Vault() != before {
		t.Fatalf("expected the reason and no change; location %v", r.settings.Vault())
	}
}

// A server location is left as typed: a path relative to the server's
// home folder is the server's to resolve, not a local path to refuse.
func TestApp_AServerPathIsNotCheckedAsALocalOne(t *testing.T) {
	fakeSSH(t)
	r := newAppRig(t)

	r.openTyped("nas:vault")

	if got := r.settings.Vault(); !got.IsRemote() || got != location(t, "nas:vault") {
		t.Fatalf("location = %v, want the server location nas:vault", got)
	}
}

// The box is labelled for what it holds: another vault to open, or on the
// error screen the location to correct.
func TestApp_TheLocationBoxIsLabelledForWhatItHolds(t *testing.T) {
	r := newAppRig(t)
	if !visibleText(r.window.Content(), "Open another vault") || visibleText(r.window.Content(), "Vault location") {
		t.Fatal("the unlock screen's box should be labelled Open another vault")
	}

	fakeSSH(t)
	r.openTyped("nas:/srv/vault")
	if r.shownScreen() != screenVaultError || !visibleText(r.window.Content(), "Vault location") ||
		visibleText(r.window.Content(), "Open another vault") {
		t.Fatal("the error screen's box should be labelled Vault location")
	}
}
