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

// A key copy whose exclusive write landed but reported an error (a lost
// reply), which another copy then put back in vlt.age (with the retired key
// it keeps), is relied on: that copy may already save secrets with the new
// key. The abandoned upgrade must leave it. (Mutant: on the key copy's
// write error, remove the key copy if it holds what this upgrade wrapped,
// whatever vlt.age holds.)
func TestUpgrade_ALostReplyKeyCopyAnotherCopyPutInVltAgeIsKept(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a", "b")
	oldKey := legacyKeyOf(t, dir)
	defer oldKey.Zero()

	var ran atomic.Bool
	var kept []byte
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return keyCopyLandsButFails{vaultFS: f, then: func(f vaultFS) {
			// Another copy, holding the lock under a misleading one or
			// after this one paused, puts the upgrade back (restoreUpgrade).
			data, err := f.ReadFile(keyCopyFile)
			if err != nil {
				t.Error(err)
				return
			}
			newKey, err := crypto.UnwrapIdentity(internalPass, data)
			if err != nil {
				t.Error(err)
				return
			}
			defer newKey.Zero()
			retired, err := crypto.WrapIdentityToKey(newKey, oldKey)
			if err != nil {
				t.Error(err)
				return
			}
			if err := f.WriteFileAtomic(retiredFile, retired); err != nil {
				t.Error(err)
			}
			if err := f.WriteFileAtomic(keyFile, data); err != nil {
				t.Error(err)
			}
			kept = data
			ran.Store(true)
		}}
	}))
	if !ran.Load() {
		t.Fatal("setup: the key copy was never written")
	}
	if s.keys.vault.PostQuantum() {
		t.Fatal("setup: the upgrade committed; the scenario needs it abandoned")
	}
	s.Close()
	<-s.Closed()

	if !exists(t, filepath.Join(dir, keyCopyFile)) {
		t.Fatalf("%s, whose key another copy put in vlt.age, was removed", keyCopyFile)
	}
	if !bytes.Equal(fileBytes(t, filepath.Join(dir, keyCopyFile)), kept) {
		t.Errorf("%s no longer holds the key in vlt.age", keyCopyFile)
	}
	again := openAt(t, dir)
	if !again.keys.vault.PostQuantum() || again.UpgradeReport().Undone() {
		t.Errorf("the next unlock: post-quantum %v, reported undone %v; want the upgraded vault", again.keys.vault.PostQuantum(), again.UpgradeReport().Undone())
	}
	assertReadable(t, again, "a", "b")
}

// A key copy whose write landed but reported an error, with vlt.age
// unchanged, is left like any other, and the next unlock that holds the
// lock finishes the upgrade with that key, not a fresh one (migrate.go:
// "the next unlock holding the lock finishes the upgrade with it").
// (Mutant: the abandon's removal ignoring "vlt.age changed" when the key
// copy's write reported an error.) Removing it would lose no secret; this
// pins the documented behaviour.
func TestUpgrade_ALostReplyKeyCopyWithVltAgeUnchangedFinishesTheUpgradeNextUnlock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a", "b")

	var ran atomic.Bool
	var kept []byte
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return keyCopyLandsButFails{vaultFS: f, then: func(f vaultFS) {
			data, err := f.ReadFile(keyCopyFile)
			if err != nil {
				t.Error(err)
			}
			kept = data
			ran.Store(true)
		}}
	}))
	if !ran.Load() {
		t.Fatal("setup: the key copy was never written")
	}
	if s.keys.vault.PostQuantum() {
		t.Fatal("setup: the upgrade committed; the scenario needs it abandoned")
	}
	s.Close()
	<-s.Closed()
	if !exists(t, filepath.Join(dir, keyCopyFile)) {
		t.Fatalf("%s was removed though vlt.age never changed", keyCopyFile)
	}

	again := openAt(t, dir)
	if !again.keys.vault.PostQuantum() || again.UpgradeReport().Undone() {
		t.Fatalf("the next unlock: post-quantum %v, reported undone %v; want the upgrade finished", again.keys.vault.PostQuantum(), again.UpgradeReport().Undone())
	}
	if !bytes.Equal(fileBytes(t, filepath.Join(dir, keyFile)), kept) {
		t.Error("the next unlock upgraded to a fresh key, not the one the key copy kept")
	}
	assertReadable(t, again, "a", "b")
}

// A folder with no secrets whose vlt.retired.age differs from this vault's
// but is encrypted to this vault's key (the same old key, wrapped again, as
// restoreUpgrade does) holds no secret of this vault: only secrets make a
// folder this vault's stale copy, which the user is told is safe to delete.
// (Mutant: compareCopied not treating vlt.retired.age as a vault-level
// file, so it decrypts and counts as an outdated secret.)
func TestCopyTo_ARetiredKeyEncryptedToThisVaultDoesntMakeAFolderItsCopy(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	defer oldKey.Zero()
	s := openAt(t, dir)
	other, err := crypto.WrapIdentityToKey(s.keys.vault, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(other, fileBytes(t, filepath.Join(dir, retiredFile))) {
		t.Fatal("setup: the rewrapped retired key has the same bytes")
	}
	dest := t.TempDir()
	if err := os.WriteFile(filepath.Join(dest, retiredFile), other, 0o600); err != nil {
		t.Fatal(err)
	}

	err = s.CopyTo(context.Background(), dest)
	if !errors.Is(err, ErrVaultExists) || errors.Is(err, ErrStaleCopy) {
		t.Errorf("CopyTo = %v; want ErrVaultExists, not ErrStaleCopy", err)
	}
}
