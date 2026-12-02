package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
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

func TestUpgrade_AnAbandonedCommitLeavesNoKeyCopy(t *testing.T) {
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

// A key copy that appears after the passphrase change looked for one (an
// abandoned upgrade writing its copy back, under the old passphrase) is
// moved to the new passphrase too.
func TestChangePassphrase_MovesAKeyCopyThatAppearedDuringTheChange(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	if err := os.Remove(filepath.Join(dir, keyCopyFile)); err != nil {
		t.Fatal(err)
	}
	oldWrapped := fileBytes(t, filepath.Join(dir, keyFile))

	var armed, ran atomic.Bool
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterStat{vaultFS: f, name: keyCopyFile, then: func(f vaultFS) {
			if !armed.CompareAndSwap(true, false) {
				return
			}
			if err := f.WriteFileExclusive(keyCopyFile, oldWrapped); err != nil {
				t.Error(err)
				return
			}
			ran.Store(true)
		}}
	}))
	armed.Store(true)
	if err := s.ChangePassphrase(context.Background(), internalPass, "a-new-passphrase"); err != nil {
		t.Fatalf("ChangePassphrase = %v", err)
	}
	if !ran.Load() {
		t.Fatal("the key copy never appeared; the scenario needs it to")
	}
	s.Close()
	<-s.Closed()

	if _, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10)); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("Open with the old passphrase = %v; want ErrWrongPassphrase", err)
	}
}
