package ui

import (
	"os"
	"path/filepath"
	"testing"

	"filippo.io/age"

	"github.com/heyjdp/vlt/internal/crypto"
)

// x25519 returns a new X25519 vault key, zeroed when the test ends.
func x25519(t *testing.T) *crypto.Identity {
	t.Helper()
	x, err := age.GenerateX25519Identity() //nolint:staticcheck // vlt still reads vaults made with X25519 keys, so tests make them
	if err != nil {
		t.Fatal(err)
	}
	id, err := crypto.ParseIdentity([]byte(x.String()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(id.Zero)
	return id
}

// undoneVault writes, in a new folder, a vault whose upgrade an older copy
// of vlt undid while changing the passphrase: vlt.age holds an X25519 key
// under testPassphrase (format 2), and vlt.keycopy.age holds the
// upgrade's post-quantum key under the passphrase from before.
func undoneVault(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "vault")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldKey := x25519(t)
	newKey, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(newKey.Zero)
	wrappedOld, err := crypto.WrapIdentity(testPassphrase, oldKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	wrappedNew, err := crypto.WrapIdentity("the passphrase from before", newKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"vlt.age":         wrappedOld,
		"vlt.json":        []byte(`{"format":2}` + "\n"),
		"vlt.keycopy.age": wrappedNew,
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// shownDialogWith reports whether a dialog over the rig's window shows a
// label containing text.
func (r *appRig) shownDialogWith(text string) bool {
	for _, o := range r.window.Canvas().Overlays().List() {
		if visibleText(o, text) {
			return true
		}
	}
	return false
}

// The upgrade report an unlock produces reaches the App: unlocking a vault
// whose upgrade was undone shows the advice for it. This is the one test
// that goes from vault files to the dialog; the advice for each report is
// tested on showUpgradeReport.
func TestApp_UnlockingAVaultWhoseUpgradeWasUndoneExplainsHowToRecover(t *testing.T) {
	r := newAppRig(t, atLocation(undoneVault(t)))

	r.unlock()

	if r.locked() {
		t.Fatalf("the passphrase vlt.age takes must unlock the vault; the screen says %q", r.screenError())
	}
	if !r.store().UpgradeReport().Undone() {
		t.Fatal("the store does not report the upgrade undone")
	}
	if !r.shownDialogWith("passphrase it had before that change") {
		t.Error("unlocking a vault whose upgrade was undone shows no dialog on how to recover")
	}
}

func TestApp_UnlockingAnOrdinaryVaultShowsNoUndoneUpgradeDialog(t *testing.T) {
	r := newAppRig(t)

	r.unlock()

	if r.locked() {
		t.Fatal("the vault did not unlock")
	}
	if r.shownDialogWith("passphrase it had before that change") {
		t.Error("an ordinary unlock shows the undone-upgrade dialog")
	}
}
