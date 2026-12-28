package store

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/heyjdp/vlt/internal/crypto"
)

// keyCopyWriteFails fails every atomic write of vlt.keycopy.age.
type keyCopyWriteFails struct {
	vaultFS
}

func (f keyCopyWriteFails) WriteFileAtomic(name string, data []byte) error {
	if name == keyCopyFile {
		return errors.New("injected: cannot write " + name)
	}
	return f.vaultFS.WriteFileAtomic(name, data)
}

func TestChangePassphrase_TheOldPassphraseNoLongerOpensTheKeyCopy(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	s := openAt(t, dir)
	if err := s.ChangePassphrase(context.Background(), internalPass, "a-new-passphrase"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	<-s.Closed()

	if _, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10)); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("Open with the passphrase from before the change = %v; want ErrWrongPassphrase", err)
	}
}

func TestChangePassphrase_IsRefusedWhenTheKeyCopyCantBeRewrapped(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	before := fileBytes(t, filepath.Join(dir, keyCopyFile))
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return keyCopyWriteFails{vaultFS: f} }))
	if err := s.ChangePassphrase(context.Background(), internalPass, "a-new-passphrase"); ChangeOf(err) != Unchanged {
		t.Fatalf("ChangePassphrase = %v; want it refused, unchanged", err)
	}
	s.Close()
	<-s.Closed()

	// Removing the key copy would give up the way back from an older
	// copy's write.
	if !bytes.Equal(before, fileBytes(t, filepath.Join(dir, keyCopyFile))) {
		t.Errorf("%s was removed or changed", keyCopyFile)
	}
	if _, err := Open(context.Background(), dir, "a-new-passphrase", quiet(), WithWorkFactor(10)); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("Open with the refused passphrase = %v; want ErrWrongPassphrase", err)
	}
	again := openAt(t, dir)
	assertReadable(t, again, "a", "b", "c")
}

func TestUpgrade_AnAbandonedCommitLeavesItsKeyCopyForTheNextUnlockToFinish(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	before := fileBytes(t, filepath.Join(dir, keyFile))

	// Another copy claims the upgrade just after this one kept its new key.
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterExclusive{vaultFS: f, name: keyCopyFile, then: func(f vaultFS) {
			if err := f.WriteFileAtomic(migratingFile, []byte("another copy's claim")); err != nil {
				t.Error(err)
			}
		}}
	}))
	assertNotUpgraded(t, s, dir, before)
	assertReadable(t, s, "a")
	kept, err := crypto.UnwrapIdentity(internalPass, fileBytes(t, filepath.Join(dir, keyCopyFile)))
	if err != nil {
		t.Fatalf("the abandoned upgrade left no key copy: %v", err)
	}
	defer kept.Zero()
	s.Close()
	<-s.Closed()
	if err := os.Remove(filepath.Join(dir, migratingFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}

	// The key copy is this upgrade's alone; the next unlock finishes it.
	again := openAt(t, dir)
	if mustPublicKey(t, again.keys.vault) != mustPublicKey(t, kept) {
		t.Error("the next unlock didn't finish the upgrade with the key copy's key")
	}
	assertReadable(t, again, "a")
}

func TestChangePassphrase_ThatCantReplaceVltAgeLeavesNeitherFileOnTheNewPassphrase(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	before := fileBytes(t, filepath.Join(dir, keyCopyFile))
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return keySwapFails{f} }))
	if err := s.ChangePassphrase(context.Background(), internalPass, "a-new-passphrase"); ChangeOf(err) != Unchanged {
		t.Fatalf("ChangePassphrase = %v; want it failed, unchanged", err)
	}
	s.Close()
	<-s.Closed()

	if !bytes.Equal(before, fileBytes(t, filepath.Join(dir, keyCopyFile))) {
		t.Errorf("%s was left on the new passphrase", keyCopyFile)
	}
	if _, err := Open(context.Background(), dir, "a-new-passphrase", quiet(), WithWorkFactor(10)); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("Open with the passphrase that wasn't set = %v; want ErrWrongPassphrase", err)
	}
}
