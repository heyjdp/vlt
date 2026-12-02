package store

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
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

func TestChangePassphrase_RemovesAKeyCopyItCannotRewrap(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return keyCopyWriteFails{vaultFS: f} }))
	if err := s.ChangePassphrase(context.Background(), internalPass, "a-new-passphrase"); err != nil {
		t.Fatalf("ChangePassphrase = %v; the change itself must still succeed", err)
	}
	s.Close()
	<-s.Closed()

	if exists(t, filepath.Join(dir, keyCopyFile)) {
		t.Errorf("%s, still under the old passphrase, was left behind", keyCopyFile)
	}
	if _, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10)); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("Open with the passphrase from before the change = %v; want ErrWrongPassphrase", err)
	}
	again, err := Open(context.Background(), dir, "a-new-passphrase", quiet(), WithWorkFactor(10))
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	assertReadable(t, again, "a", "b", "c")
}

func TestUpgrade_AnAbandonedCommitLeavesNoKeyCopy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	before := fileBytes(t, filepath.Join(dir, keyFile))

	// Another copy claims the upgrade just after this one kept its new key.
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterExclusive{vaultFS: f, name: keyCopyFile, then: func(f vaultFS) {
			_ = f.WriteFileAtomic(migratingFile, []byte("another copy's claim"))
		}}
	}))
	assertNotUpgraded(t, s, dir, before)
	// Left behind, it would make the next unlock take the vault for one
	// whose upgrade an older copy undid.
	if exists(t, filepath.Join(dir, keyCopyFile)) {
		t.Errorf("the abandoned upgrade left its key in %s", keyCopyFile)
	}
	assertReadable(t, s, "a")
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
