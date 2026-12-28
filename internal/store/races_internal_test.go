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

// afterWrite runs then once name has been written atomically, as another
// copy of vlt acting at that moment would.
type afterWrite struct {
	vaultFS
	name string
	then func(vaultFS)
}

func (f afterWrite) WriteFileAtomic(name string, data []byte) error {
	err := f.vaultFS.WriteFileAtomic(name, data)
	if name == f.name {
		f.then(f.vaultFS)
	}
	return err
}

// assertNotUpgraded fails unless s kept the X25519 key and vlt.age is still
// wrappedBefore.
func assertNotUpgraded(t *testing.T, s *Store, dir string, wrappedBefore []byte) {
	t.Helper()
	if s.keys.vault.PostQuantum() {
		t.Error("the upgrade committed although the vault changed under it")
	}
	if !bytes.Equal(wrappedBefore, fileBytes(t, filepath.Join(dir, keyFile))) {
		t.Error("vlt.age was replaced")
	}
}

func TestUpgrade_AbandonsItsCommitIfTheKeptOldKeyIsReplacedJustBefore(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	before := fileBytes(t, filepath.Join(dir, keyFile))
	other, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	defer other.Zero()
	theirRetired, err := crypto.WrapIdentityToKey(other, legacyKeyOf(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterWrite{vaultFS: f, name: retiredFile, then: func(f vaultFS) {
			_ = f.WriteFileAtomic(retiredFile, theirRetired)
		}}
	}))
	assertNotUpgraded(t, s, dir, before)
	assertReadable(t, s, "a")
}

func TestUpgrade_AbandonsItsCommitIfItsClaimIsReplacedAndLeavesTheOtherClaim(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	before := fileBytes(t, filepath.Join(dir, keyFile))
	theirClaim := []byte("another copy's claim")

	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterWrite{vaultFS: f, name: retiredFile, then: func(f vaultFS) {
			_ = f.WriteFileAtomic(migratingFile, theirClaim)
		}}
	}))
	assertNotUpgraded(t, s, dir, before)
	if !bytes.Equal(theirClaim, fileBytes(t, filepath.Join(dir, migratingFile))) {
		t.Error("an abandoned upgrade removed a claim that was not its own")
	}
}

func TestUpgrade_LeavesTheOldKeyAnotherCopysUpgradeKeptAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a", "b")

	o := buildOptions([]Option{WithWorkFactor(10)})
	slow, err := open(context.Background(), localFS{root: dir}, Location{Path: dir}, internalPass, quiet(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(slow.Close)
	// Another copy upgrades and stops before rewriting: secrets are still
	// encrypted to the old key, which only its vlt.retired.age keeps.
	other := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return listingFails{vaultFS: f} }))
	other.Close()
	<-other.Closed()
	kept := fileBytes(t, filepath.Join(dir, retiredFile))

	slow.lock(context.Background())
	if err := slow.upgradeKey(context.Background(), internalPass); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(kept, fileBytes(t, filepath.Join(dir, retiredFile))) {
		t.Fatal("vlt.retired.age of the other copy's upgrade was overwritten")
	}
	slow.Close()
	<-slow.Closed()
	assertReadable(t, openAt(t, dir), "a", "b")
}

func TestOpen_ARewriteFlagWithoutTheOldKeyStillUnlocks(t *testing.T) {
	t.Parallel()
	dir := closedVault(t)
	writeSecretsTo(t, dir, legacyVaultKey(t), "late")
	if err := os.WriteFile(filepath.Join(dir, formatFile), []byte(`{"format":3,"rewrite":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	s := openAt(t, dir)
	if _, err := s.Get(context.Background(), "late", "work"); !errors.Is(err, errNoRetiredKey) {
		t.Fatalf("Get = %v; want errNoRetiredKey", err)
	}
}

func TestUpgrade_ACancelledUnlockDoesNotUpgrade(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	before := fileBytes(t, filepath.Join(dir, keyFile))
	o := buildOptions([]Option{WithWorkFactor(10)})
	s, err := open(context.Background(), localFS{root: dir}, Location{Path: dir}, internalPass, quiet(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	s.lock(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := s.upgradeKey(ctx, internalPass); !errors.Is(err, context.Canceled) {
		t.Fatalf("upgradeKey = %v; want context.Canceled", err)
	}
	assertNotUpgraded(t, s, dir, before)
	if _, err := os.Stat(filepath.Join(dir, migratingFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a cancelled upgrade left a claim: %v", err)
	}
}

func TestOpen_AVaultWithSecretsLeftToRewriteOpenElsewhereIsReadAndLeftForLater(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a", "b")
	// An upgrade committed and stopped before rewriting anything.
	first := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return listingFails{vaultFS: f} }))
	first.Close()
	<-first.Closed()
	before := fileBytes(t, filepath.Join(dir, rels[0]))
	plantLockAt(t, dir, &LockInfo{Host: "laptop.local", PID: 4242, Token: "theirs"})

	s := openAt(t, dir)
	assertReadable(t, s, "a", "b")
	if !bytes.Equal(before, fileBytes(t, filepath.Join(dir, rels[0]))) {
		t.Error("a copy without the lock rewrote a secret")
	}
	if m, err := readMarker(localFS{root: dir}); err != nil || m.Format != 3 || !m.Rewrite {
		t.Errorf("vlt.json = %+v (%v); want format 3 with secrets left to rewrite", m, err)
	}
	s.Close()
	<-s.Closed()

	if err := os.Remove(filepath.Join(dir, lockFile)); err != nil {
		t.Fatal(err)
	}
	assertReadable(t, openAt(t, dir), "a", "b")
	assertPostQuantum(t, dir, rels)
}

func TestExists_AFolderHoldingOnlyARetiredKeyIsAVault(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, retiredFile), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Exists(context.Background(), dir)
	if err != nil || !got {
		t.Fatalf("Exists = %v, %v; want true", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !hasVaultMarker(entries) {
		t.Error("a folder with vlt.retired.age is a vault, never a group")
	}
}
