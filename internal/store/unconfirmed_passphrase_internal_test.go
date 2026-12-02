package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// unconfirmedWriteFails fails every atomic write of vlt.unconfirmed.age.
type unconfirmedWriteFails struct {
	vaultFS
}

func (f unconfirmedWriteFails) WriteFileAtomic(name string, data []byte) error {
	if name == unconfirmedFile {
		return errors.New("injected: cannot write " + name)
	}
	return f.vaultFS.WriteFileAtomic(name, data)
}

func TestChangePassphrase_TheOldPassphraseNoLongerOpensAnUnconfirmedUpgrade(t *testing.T) {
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

func TestChangePassphrase_RemovesAnUnconfirmedKeyItCannotRewrap(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return unconfirmedWriteFails{vaultFS: f} }))
	if err := s.ChangePassphrase(context.Background(), internalPass, "a-new-passphrase"); err != nil {
		t.Fatalf("ChangePassphrase = %v; the change itself must still succeed", err)
	}
	s.Close()
	<-s.Closed()

	if exists(t, filepath.Join(dir, unconfirmedFile)) {
		t.Errorf("%s, still under the old passphrase, was left behind", unconfirmedFile)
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

func TestOpen_RecordsAMissingUpgradeTimeAndConfirmsAnHourLater(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	// vlt.json lost the time of the commit (rewritten by a copy that
	// doesn't know it, or not copied).
	if err := os.WriteFile(filepath.Join(dir, formatFile), []byte(`{"format":3}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := openAt(t, dir, laterBy(2*time.Hour))
	if !exists(t, filepath.Join(dir, unconfirmedFile)) {
		t.Errorf("an unlock with no recorded commit time removed %s at once", unconfirmedFile)
	}
	if m, _ := readMarker(localFS{root: dir}); m.Upgraded == nil {
		t.Error("the unlock didn't record a time to wait from")
	}
	assertReadable(t, s, "a", "b", "c")
	s.Close()
	<-s.Closed()

	later := openAt(t, dir, laterBy(4*time.Hour))
	if exists(t, filepath.Join(dir, unconfirmedFile)) {
		t.Errorf("an unlock an hour after the recorded time left %s", unconfirmedFile)
	}
	assertReadable(t, later, "a", "b", "c")
}

func TestUpgrade_AnAbandonedCommitLeavesNoUnconfirmedKey(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	before := fileBytes(t, filepath.Join(dir, keyFile))

	// Another copy claims the upgrade just after this one kept its new key.
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterExclusive{vaultFS: f, name: unconfirmedFile, then: func(f vaultFS) {
			_ = f.WriteFileAtomic(migratingFile, []byte("another copy's claim"))
		}}
	}))
	assertNotUpgraded(t, s, dir, before)
	// Left behind, it would make the next unlock take the vault for one
	// whose upgrade an older copy undid.
	if exists(t, filepath.Join(dir, unconfirmedFile)) {
		t.Errorf("the abandoned upgrade left its key in %s", unconfirmedFile)
	}
	assertReadable(t, s, "a")
}

func TestChangePassphrase_ThatCantReplaceVltAgeLeavesNeitherFileOnTheNewPassphrase(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	before := fileBytes(t, filepath.Join(dir, unconfirmedFile))
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return keySwapFails{f} }))
	if err := s.ChangePassphrase(context.Background(), internalPass, "a-new-passphrase"); ChangeOf(err) != Unchanged {
		t.Fatalf("ChangePassphrase = %v; want it failed, unchanged", err)
	}
	s.Close()
	<-s.Closed()

	if !bytes.Equal(before, fileBytes(t, filepath.Join(dir, unconfirmedFile))) {
		t.Errorf("%s was left on the new passphrase", unconfirmedFile)
	}
	if _, err := Open(context.Background(), dir, "a-new-passphrase", quiet(), WithWorkFactor(10)); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("Open with the passphrase that wasn't set = %v; want ErrWrongPassphrase", err)
	}
}
