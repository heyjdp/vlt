package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/heyjdp/vlt/internal/crypto"
)

// An older copy put the old key back under the same passphrase, but
// vlt.retired.age is not the one the key copy's upgrade kept (another
// upgrade's, or damaged). The Store must not put the key copy back in
// vlt.age: that file is then the only one holding the old key, and what an
// older copy goes on saving with it would become unreadable.
func TestOpen_LeavesVltAgeAloneWhenTheRetiredKeyIsntTheKeyCopys(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	revert(t, dir, oldKey, internalPass, true)
	writeSecretsTo(t, dir, oldKey, "d")
	other, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	defer other.Zero()
	foreign, err := crypto.WrapIdentityToKey(other, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, retiredFile), foreign, 0o600); err != nil {
		t.Fatal(err)
	}
	before := fileBytes(t, filepath.Join(dir, keyFile))

	s := openAt(t, dir)
	if !s.UpgradeUndone() {
		t.Error("UpgradeUndone = false; want true: the upgrade can't be put back")
	}
	assertReadable(t, s, "a", "b", "c", "d")
	s.Close()
	<-s.Closed()
	if !bytes.Equal(before, fileBytes(t, filepath.Join(dir, keyFile))) {
		t.Fatal("vlt.age was replaced although vlt.retired.age doesn't hold the old key")
	}

	// An older copy saves again with the key in vlt.age.
	writeSecretsTo(t, dir, oldKey, "e")
	again := openAt(t, dir)
	assertReadable(t, again, "d", "e")
}

// Unlocked with the passphrase an older copy set while putting the old key
// back, the Store is on that X25519 key, which every copy holding vlt.age
// reads: it saves with it, and the earlier passphrase, recovering the
// upgrade, reads what it saved.
func TestCreate_AStoreOnAnUndoneUpgradesKeySavesWithTheKeyInVltAge(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	const theirPass = "their-new-passphrase"
	revert(t, dir, oldKey, theirPass, false)

	s, err := Open(context.Background(), dir, theirPass, quiet(), WithWorkFactor(10))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if !s.UpgradeUndone() {
		t.Fatal("setup: UpgradeUndone = false; want true")
	}
	if err := s.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "e", Group: "work", Value: "pw-e"}); err != nil {
		t.Fatalf("Create = %v; want it saved with the key in vlt.age", err)
	}
	if got := stanzas(t, filepath.Join(dir, "work", "e.age")); len(got) != 1 || got[0] != "X25519" {
		t.Errorf("the secret is encrypted to %v; want the X25519 key in vlt.age", got)
	}
	s.Close()
	<-s.Closed()

	recovered := openAt(t, dir)
	assertReadable(t, recovered, "a", "b", "c", "e")
}

// An X25519 vault whose vlt.keycopy.age can't be read (permission denied,
// a flaky server) still unlocks, and isn't reported as an undone upgrade:
// not knowing is not a reason to refuse. The
// file is neither replaced nor removed, and vlt.age keeps its key, since
// the upgrade can't write its key copy over another.
func TestOpen_AnX25519VaultWithAnUnreadableKeyCopyUnlocksAndLeavesBothFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	oldKey := legacyKeyOf(t, dir)
	defer oldKey.Zero()
	newKey, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	defer newKey.Zero()
	kept, err := crypto.WrapIdentity(internalPass, newKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, keyCopyFile), kept, 0o600); err != nil {
		t.Fatal(err)
	}
	keyBefore := fileBytes(t, filepath.Join(dir, keyFile))

	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return unreadableKeyCopy{f} }))
	if s.UpgradeUndone() {
		t.Error("a key copy that couldn't be read is reported as an undone upgrade")
	}
	assertReadable(t, s, "a")
	s.Close()
	<-s.Closed()
	if !bytes.Equal(keyBefore, fileBytes(t, filepath.Join(dir, keyFile))) {
		t.Error("vlt.age was replaced")
	}
	if !bytes.Equal(kept, fileBytes(t, filepath.Join(dir, keyCopyFile))) {
		t.Errorf("%s was replaced", keyCopyFile)
	}
}

// kc6ChangeOnFirstKeyRead lets another copy of this version change the
// passphrase (key copy first, then vlt.age) right after the first read,
// once armed, of either file, as a change made in the middle of CopyTo.
type kc6ChangeOnFirstKeyRead struct {
	vaultFS
	armed  *atomic.Bool
	change func(vaultFS)
}

func (f kc6ChangeOnFirstKeyRead) ReadFile(name string) ([]byte, error) {
	data, err := f.vaultFS.ReadFile(name)
	if (name == keyFile || name == keyCopyFile) && f.armed.CompareAndSwap(true, false) {
		f.change(f.vaultFS)
	}
	return data, err
}

// A passphrase change made while CopyTo copies the two key files must
// leave the copy opening with the new passphrase, whatever the old one does
// to it first: the key copy is read after vlt.age, so it is never older.
func TestCopyTo_APassphraseChangeMidCopyIsNeverUndoneByTheOldPassphrase(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	const newPass = "the-new-passphrase"
	var armed atomic.Bool
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return kc6ChangeOnFirstKeyRead{vaultFS: f, armed: &armed, change: func(f vaultFS) {
			key, err := crypto.UnwrapIdentity(internalPass, fileBytes(t, filepath.Join(dir, keyFile)))
			if err != nil {
				t.Error(err)
				return
			}
			defer key.Zero()
			wrapped, err := crypto.WrapIdentity(newPass, key, 10)
			if err != nil {
				t.Error(err)
				return
			}
			for _, name := range []string{keyCopyFile, keyFile} {
				if err := f.WriteFileAtomic(name, wrapped); err != nil {
					t.Error(err)
				}
			}
		}}
	}))
	dest := filepath.Join(t.TempDir(), "copy")
	armed.Store(true)
	if err := s.CopyTo(context.Background(), dest); err != nil {
		t.Fatal(err)
	}
	if armed.Load() {
		t.Fatal("setup: CopyTo read neither key file; the change never ran")
	}

	// The old passphrase may still open the copy (its vlt.age predates the
	// change), but must not undo the change.
	if old, err := Open(context.Background(), dest, internalPass, quiet(), WithWorkFactor(10)); err == nil {
		old.Close()
		<-old.Closed()
	} else if !errors.Is(err, ErrWrongPassphrase) {
		t.Fatal(err)
	}
	s2, err := Open(context.Background(), dest, newPass, quiet(), WithWorkFactor(10))
	if err != nil {
		t.Fatalf("the new passphrase doesn't open the copy: %v", err)
	}
	t.Cleanup(s2.Close)
	assertReadable(t, s2, "a", "b", "c")
}

// A destination holding only another vault's vlt.keycopy.age (a copy of it
// stopped just before vlt.age) holds that vault's only copy of its key:
// CopyTo refuses it and leaves the file as it was.
func TestCopyTo_RefusesADestinationHoldingAnotherVaultsKeyCopy(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	s := openAt(t, dir)
	dest := t.TempDir()
	theirs := []byte("another vault's key copy")
	if err := os.WriteFile(filepath.Join(dest, keyCopyFile), theirs, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := s.CopyTo(context.Background(), dest); !errors.Is(err, ErrVaultExists) {
		t.Errorf("CopyTo = %v; want ErrVaultExists", err)
	}
	if !bytes.Equal(theirs, fileBytes(t, filepath.Join(dest, keyCopyFile))) {
		t.Errorf("the other vault's %s was replaced", keyCopyFile)
	}
}

// A vault kept inside this one's folder whose only marker is its key copy
// (vlt.json lost) is not one of its groups: its vlt.age is not counted as
// a secret that can't be read.
func TestContents_SkipsAVaultInsideTheVaultMarkedOnlyByItsKeyCopy(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	nested := filepath.Join(dir, "backup")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{keyFile, keyCopyFile} {
		if err := os.WriteFile(filepath.Join(nested, name), []byte("the nested vault's key"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := openAt(t, dir)
	got, err := s.Contents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Secrets) != 3 || len(got.Unreadable) != 0 {
		t.Errorf("Contents: %d secrets, unreadable %v; want a, b and c, nothing unreadable", len(got.Secrets), got.Unreadable)
	}
}
