package ui

import (
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

// withRecentVaults saves texts as the recent vaults, most recent first.
func withRecentVaults(texts ...string) func(*Settings) {
	return func(s *Settings) { s.prefs.SetStringList(prefRecentVaults, texts) }
}

// picker is the vault picker on the screen shown, failing the test if
// there is none.
func (r *appRig) picker() *vaultPicker {
	r.t.Helper()
	p := r.app.picker
	if p == nil {
		r.t.Fatalf("the %v screen offers no other vault", r.shownScreen())
	}
	return p
}

// openTyped types text over the picker's location and opens it.
func (r *appRig) openTyped(text string) {
	r.t.Helper()
	p := r.picker()
	p.entry.SetText("")
	test.Type(p.entry, text)
	test.Tap(p.openBtn)
}

// The case that asked for it: the server moved to another address. The
// error screen shows the location, to correct and open.
func TestApp_AServerThatMovedCanBeCorrectedOnTheErrorScreen(t *testing.T) {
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
		t.Fatal("the fake ssh can't reach the new address either; its error screen should show it")
	}
}

// A recent vault is opened by choosing it, and once that is unlocked, the
// vault left is first among the recent ones.
func TestApp_ChoosingARecentVaultShowsItsUnlockScreen(t *testing.T) {
	other := filepath.Join(t.TempDir(), "other")
	newVaultWith(t, other)
	r := newAppRig(t, withSettings(withRecentVaults(other, "me@nas:/srv/vault")))
	first := r.settings.Vault()
	r.unlock()
	r.lock()

	recent := r.picker().recent
	if recent == nil || len(recent.Options) != 2 {
		t.Fatalf("expected two recent vaults, got %v", recent)
	}
	recent.SetSelectedIndex(0)

	if r.settings.Vault() != localAt(other) || r.shownScreen() != screenUnlock {
		t.Fatalf("expected the unlock screen for %s, location %v, screen %v", other, r.settings.Vault(), r.shownScreen())
	}
	r.unlock()
	r.lock()
	if got := r.settings.RecentVaults(); len(got) == 0 || got[0] != first {
		t.Fatalf("RecentVaults() = %v, want %v first", got, first)
	}
}

// A new local folder can be typed or browsed to; a folder without a vault
// shows the create screen, as a server location without one does.
func TestApp_BrowsingFillsTheLocationToOpen(t *testing.T) {
	r := newAppRig(t)
	folder := t.TempDir()
	uri, err := storage.ListerForURI(storage.NewFileURI(folder))
	if err != nil {
		t.Fatal(err)
	}

	if got := r.picker().entry.Text; got != "" {
		t.Fatalf("the unlock screen names the vault; the box should be empty, holds %q", got)
	}
	test.Tap(r.picker().browseBtn)
	r.pick.answerFolder(t, uri, nil)
	if got := r.picker().entry.Text; got != folder {
		t.Fatalf("the location box holds %q, want %q", got, folder)
	}
	if r.settings.Vault() == localAt(folder) {
		t.Fatal("browsing must only fill the box; Open opens it")
	}
	test.Tap(r.picker().openBtn)

	if r.settings.Vault() != localAt(folder) || r.shownScreen() != screenCreate {
		t.Fatalf("expected the create screen for %s, got %v at %v", folder, r.shownScreen(), r.settings.Vault())
	}
}

// A location that can't be used is refused with the reason, and nothing
// changes.
func TestApp_ABadLocationIsRefusedWithTheReason(t *testing.T) {
	r := newAppRig(t)
	before := r.settings.Vault()

	for text, want := range map[string]string{
		"nas:": "Invalid vault location: \"nas:\" names no folder on the server",
		"   ":  "Enter a folder, or user@host:/path on an SSH server",
	} {
		r.openTyped(text)
		if l := r.picker().errorLabel; !l.Visible() || l.Text != want {
			t.Errorf("%q: error %q (shown %v), want %q", text, l.Text, l.Visible(), want)
		}
		if r.settings.Vault() != before || r.shownScreen() != screenUnlock {
			t.Fatalf("%q changed the location to %v", text, r.settings.Vault())
		}
	}
}

// The unlock and error screens offer another vault, typed, browsed to or
// recent, and the create screen the recent ones (its own buttons open a
// folder or a server); none does while VLT_VAULT_DIR fixes the location.
func TestApp_EveryStartScreenOffersAnotherVault(t *testing.T) {
	fakeSSH(t)
	recent := withSettings(withRecentVaults("/elsewhere"))
	for name, opts := range map[string][]rigOption{
		"unlock": {recent},
		"create": {withoutVault(), recent},
		"error":  {atLocation("nas:/srv/vault"), recent},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAppRig(t, opts...)
			if name == "create" {
				if r.app.picker != nil || r.createScreen().recent == nil {
					t.Fatal("the create screen should offer the recent vaults, and no second box")
				}
			} else if p := r.picker(); p.recent == nil || p.browseBtn == nil {
				t.Fatalf("the %v screen should offer the recent vaults and Browse", r.shownScreen())
			}
			fixed := newAppRig(t, append(opts, withSettings(vaultFromEnv))...)
			if fixed.app.picker != nil || findDeep(fixed.window.Content(), func(o fyne.CanvasObject) bool {
				_, ok := o.(*widget.Select)
				return ok
			}) != nil {
				t.Fatalf("VLT_VAULT_DIR fixes the location; the %v screen must not offer another", fixed.shownScreen())
			}
		})
	}
}

// Choosing a recent vault on the create screen shows that vault's screen.
func TestApp_TheCreateScreenOpensARecentVault(t *testing.T) {
	other := filepath.Join(t.TempDir(), "other")
	newVaultWith(t, other)
	r := newAppRig(t, withoutVault(), withSettings(withRecentVaults(other)))

	r.createScreen().recent.SetSelectedIndex(0)

	if r.settings.Vault() != localAt(other) || r.shownScreen() != screenUnlock {
		t.Fatalf("expected the unlock screen for %s, got %v at %v", other, r.shownScreen(), r.settings.Vault())
	}
}
