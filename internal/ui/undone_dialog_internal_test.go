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
// blocks it, as Store.UpgradeBlockedBy does, and doesn't send the user to
// restore vlt.retired.age, which is there.
func TestApp_UnlockingAVaultWhoseUpgradeIsBlockedNamesTheBlockingFile(t *testing.T) {
	r := newAppRig(t, atLocation(blockedUndoneVault(t)))

	r.unlock()

	if r.locked() {
		t.Fatalf("the passphrase vlt.keycopy.age takes must unlock the vault; the screen says %q", r.screenError())
	}
	if got := r.store().UpgradeBlockedBy(); got != "work/stray.age" {
		t.Fatalf("setup: UpgradeBlockedBy = %q; want work/stray.age", got)
	}
	if !r.shownDialogWith("work/stray.age") {
		t.Error("the undone-upgrade dialog doesn't name the file that blocks putting the upgrade back")
	}
	if r.shownDialogWith("restore it from a backup") {
		t.Error("the dialog says to restore vlt.retired.age, which is there")
	}
}
