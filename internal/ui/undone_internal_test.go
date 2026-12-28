package ui

import (
	"os"
	"path/filepath"
	"testing"

	"filippo.io/age"

	"github.com/heyjdp/vlt/internal/crypto"
	"github.com/heyjdp/vlt/internal/store"
	"github.com/heyjdp/vlt/internal/testutil"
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

// blockedUndoneVault writes, in a new folder, a vault whose upgrade an
// older copy of vlt undid with another X25519 key than the one the upgrade
// replaced: vlt.age holds that other key under another passphrase,
// vlt.keycopy.age the upgrade's post-quantum key under testPassphrase,
// vlt.retired.age the replaced key, and work/stray.age is encrypted to the
// other key. Unlocking with testPassphrase can't put the upgrade back:
// work/stray.age blocks it.
func blockedUndoneVault(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "vault")
	if err := os.MkdirAll(filepath.Join(dir, "work"), 0o700); err != nil {
		t.Fatal(err)
	}
	retired, other := x25519(t), x25519(t)
	pq, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pq.Zero)
	wrappedOther, err := crypto.WrapIdentity("their passphrase", other, 10)
	if err != nil {
		t.Fatal(err)
	}
	wrappedPQ, err := crypto.WrapIdentity(testPassphrase, pq, 10)
	if err != nil {
		t.Fatal(err)
	}
	wrappedRetired, err := crypto.WrapIdentityToKey(pq, retired)
	if err != nil {
		t.Fatal(err)
	}
	stray, err := crypto.Encrypt(other, []byte(`{"name":"stray"}`))
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"vlt.age":         wrappedOther,
		"vlt.json":        []byte(`{"format":2}` + "\n"),
		"vlt.keycopy.age": wrappedPQ,
		"vlt.retired.age": wrappedRetired,
		"work/stray.age":  stray,
	} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The dialog for an upgrade that can't be put back names the file that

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

// The upgrade report an unlock produces reaches the App whole: unlocking a
// vault whose upgrade is blocked by a secret on another key names that file
// (Reason and BlockedBy both cross), and doesn't send the user to restore
// vlt.retired.age, which is there. These two tests are the only ones that
// go from vault files to the dialogs; the advice for each report is tested
// on showUpgradeReport. (Mutants: showOutcome passing only the reason, or
// unlocked replacing the report.)
func TestApp_UnlockingAVaultWhoseUpgradeIsBlockedNamesTheBlockingFile(t *testing.T) {
	r := newAppRig(t, atLocation(blockedUndoneVault(t)))

	r.unlock()

	if r.locked() {
		t.Fatalf("the passphrase vlt.keycopy.age takes must unlock the vault; the screen says %q", r.screenError())
	}
	if got := r.store().UpgradeReport(); got.Reason != store.UndoneOtherKey || got.BlockedBy != "work/stray.age" {
		t.Fatalf("setup: UpgradeReport = %+v; want UndoneOtherKey blocked by work/stray.age", got)
	}
	if !r.shownDialogWith("work/stray.age") {
		t.Error("the undone-upgrade dialog doesn't name the file that blocks putting the upgrade back")
	}
	if r.shownDialogWith("restore it from a backup") {
		t.Error("the dialog says to restore vlt.retired.age, which is there")
	}
}

// Unlocking a format-1 vault whose migration left a file it couldn't
// decrypt lists that file: the report's Skipped crosses to the dialog.
// (Mutant: showOutcome dropping Skipped.)
func TestApp_UnlockingALegacyVaultListsTheFilesItSkipped(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vault")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	testutil.WriteLegacyVault(t, dir, testPassphrase, testutil.PasswordSecret("good", "g", "work"))
	stray := testutil.EncryptWithPassphrase(t, "another passphrase", []byte(`{"name":"stray"}`))
	if err := os.WriteFile(filepath.Join(dir, "work", "stray.age"), stray, 0o600); err != nil {
		t.Fatal(err)
	}
	r := newAppRig(t, atLocation(dir))

	r.unlock()

	if r.locked() {
		t.Fatalf("the vault did not unlock; the screen says %q", r.screenError())
	}
	if !r.shownDialogWith("work/stray.age") {
		t.Error("the not-migrated dialog doesn't list the file migration left")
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
