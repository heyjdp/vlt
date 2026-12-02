package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/heyjdp/vlt/internal/crypto"
	"github.com/heyjdp/vlt/internal/store"
)

// undoneVaultFor writes, in a new folder, a format-2 vault whose upgrade an
// older copy of vlt undid, for why:
//   - UndoneNoRetiredKey: vlt.age holds an X25519 key under another
//     passphrase, vlt.keycopy.age the upgrade's post-quantum key under
//     testPassphrase, and there is no vlt.retired.age;
//   - UndoneOtherKey: vlt.age holds an X25519 key under testPassphrase,
//     vlt.keycopy.age the post-quantum key under it too, and
//     vlt.retired.age another X25519 key than vlt.age's.
func undoneVaultFor(t *testing.T, why store.UndoneReason) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "vault")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	inKeyFile, replaced := x25519(t), x25519(t)
	pq, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pq.Zero)
	keyFilePass := "their passphrase"
	if why == store.UndoneOtherKey {
		keyFilePass = testPassphrase
	}
	wrappedKey, err := crypto.WrapIdentity(keyFilePass, inKeyFile, 10)
	if err != nil {
		t.Fatal(err)
	}
	wrappedPQ, err := crypto.WrapIdentity(testPassphrase, pq, 10)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"vlt.age":         wrappedKey,
		"vlt.json":        []byte(`{"format":2}` + "\n"),
		"vlt.keycopy.age": wrappedPQ,
	}
	if why == store.UndoneOtherKey {
		if files["vlt.retired.age"], err = crypto.WrapIdentityToKey(pq, replaced); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The dialog after an unlock that can't put an undone upgrade back gives
// the advice for the reason the Store reports, not the default
// (another passphrase) for every vault. (Mutant: the call passing a fixed
// reason to upgradeUndoneMessage.)
func TestApp_UnlockingAnUndoneVaultShowsTheAdviceForItsReason(t *testing.T) {
	tests := []struct {
		name    string
		why     store.UndoneReason
		want    string
		notWant string
	}{
		{"no retired key", store.UndoneNoRetiredKey, "restore it from a backup", "passphrase it had before that change"},
		{"another key in vlt.age", store.UndoneOtherKey, "holds a key the upgrade didn't replace", "restore it from a backup"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newAppRig(t, atLocation(undoneVaultFor(t, tt.why)))

			r.unlock()

			if r.locked() {
				t.Fatalf("testPassphrase must unlock the vault; the screen says %q", r.screenError())
			}
			if got := r.store().UpgradeUndoneReason(); got != tt.why {
				t.Fatalf("setup: UpgradeUndoneReason = %d; want %d", got, tt.why)
			}
			if !r.shownDialogWith(tt.want) {
				t.Errorf("the undone-upgrade dialog doesn't say %q", tt.want)
			}
			if r.shownDialogWith(tt.notWant) {
				t.Errorf("the undone-upgrade dialog says %q, advice for another reason", tt.notWant)
			}
		})
	}
}

// Each reason's message carries the steps that get the user out of it, not
// only the diagnosis. (Mutants: dropping "Quit older copies", the
// "Until then" workaround, or the lock before the unlock.)
func TestUpgradeUndoneMessage_GivesTheStepsForEachReason(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		why  store.UndoneReason
		want []string
	}{
		{"another passphrase", store.UndoneOtherPassphrase, []string{"quit older copies of vlt", "then lock the vault and unlock it with the passphrase"}},
		{"no retired key", store.UndoneNoRetiredKey, []string{"restore it from a backup", "Until then, secrets on the previous key can be read by unlocking with the passphrase the vault key file takes now"}},
		{"another key", store.UndoneOtherKey, []string{"Quit older copies of vlt", "secrets on that key can be read by unlocking with this passphrase"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := strings.Join(strings.Fields(upgradeUndoneMessage(tt.why, "")), " ")
			for _, want := range tt.want {
				if !strings.Contains(got, want) {
					t.Errorf("message = %q; want it to say %q", got, want)
				}
			}
		})
	}
}
