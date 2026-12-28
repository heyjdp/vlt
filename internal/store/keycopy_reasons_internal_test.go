package store

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
)

// An older copy put the old key back under the same passphrase; the next
// unlock can't read vlt.retired.age (an error other than fs.ErrNotExist,
// e.g. a server refusing the read). It can't tell which key that file
// holds, so it leaves the upgrade for a later unlock: it doesn't keep the
// key in vlt.age in vlt.retired.age over a key it couldn't read, doesn't
// replace vlt.age, and doesn't start a new upgrade over the key copy (no
// claim, which would stop older copies unlocking meanwhile). A later unlock
// that reads the file puts the upgrade back. (Mutants: holdKeyCopy's read
// error falling through to the lost-file path; upgradeKey without its
// `case s.keys.pqKey != nil`.)
func TestOpen_AnUnreadableRetiredKeyLeavesTheUpgradeForALaterUnlock(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	defer oldKey.Zero()
	revert(t, dir, oldKey, internalPass, true)
	keyBefore := fileBytes(t, filepath.Join(dir, keyFile))
	retiredBefore := fileBytes(t, filepath.Join(dir, retiredFile))

	var tries atomic.Int32
	rec := &recordingFS{}
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		rec.vaultFS = f
		return readFails{vaultFS: rec, name: retiredFile, tries: &tries}
	}))
	if tries.Load() == 0 {
		t.Fatal("setup: vlt.retired.age was never read")
	}
	if s.keys.vault.PostQuantum() {
		t.Error("the upgrade was put back although vlt.retired.age couldn't be read")
	}
	// Every secret reads (with both keys), so nothing is to be reported:
	// the dialog for an undone upgrade would send the user to another
	// passphrase.
	if s.UpgradeReport().Undone() {
		t.Errorf("Undone = true (reason %d); want false: the upgrade is only postponed", s.UpgradeReport().Reason)
	}
	assertReadable(t, s, "a", "b", "c")
	s.Close()
	<-s.Closed()

	rec.mu.Lock()
	writes := slices.Clone(rec.writes)
	rec.mu.Unlock()
	for _, name := range []string{keyFile, retiredFile, migratingFile} {
		if slices.Contains(writes, name) {
			t.Errorf("the unlock wrote %s (writes: %v); want the vault left for a later unlock", name, writes)
		}
	}
	if !bytes.Equal(keyBefore, fileBytes(t, filepath.Join(dir, keyFile))) {
		t.Error("vlt.age was replaced")
	}
	if !bytes.Equal(retiredBefore, fileBytes(t, filepath.Join(dir, retiredFile))) {
		t.Error("vlt.retired.age, which couldn't be read, was overwritten")
	}

	again := openAt(t, dir)
	if !again.keys.vault.PostQuantum() || again.UpgradeReport().Undone() {
		t.Errorf("the next unlock: upgrade put back %v, reported undone %v; want it put back", again.keys.vault.PostQuantum(), again.UpgradeReport().Undone())
	}
	assertReadable(t, again, "a", "b", "c")
	assertRetiredHolds(t, dir, oldKey)
}

// openKeyCopy's Store that won't put the upgrade back because a secret is
// on another X25519 key reports why: UndoneOtherKey, as BlockedBy
// says, not NotUndone while Undone is true. (Mutant: restoreUpgrade
// setting s.keys.undone and s.keys.undoneBy but not s.keys.undoneWhy.)
func TestUpgradeReport_ReasonIsOtherKeyWhenASecretBlocksPuttingTheUpgradeBack(t *testing.T) {
	t.Parallel()
	dir, _ := withForeignSecret(t, "their-new-passphrase")

	s := openAt(t, dir)
	if s.UpgradeReport().BlockedBy == "" {
		t.Fatal("setup: no secret blocks putting the upgrade back")
	}
	if !s.UpgradeReport().Undone() || s.UpgradeReport().Reason != UndoneOtherKey {
		t.Errorf("Undone = %v, reason %d; want true, UndoneOtherKey", s.UpgradeReport().Undone(), s.UpgradeReport().Reason)
	}
}

// Two copies of this version both take the lock (two computers with the
// same name). B's upgrade keeps its key copy, then can't keep the old key
// in vlt.retired.age. Just then X unlocks, finds B's key copy beside the
// X25519 key with no vlt.retired.age, keeps the key in vlt.age there
// itself (holdKeyCopy's lost-file path), puts B's key in vlt.age and
// rewrites the secrets to it. B abandons: its key copy, now the only copy
// of the vault key besides vlt.age, must stay, or an older copy's write in
// flight that puts the old key back loses every secret X rewrote.
// (Mutant: abandon removing the key copy after the failed retired write.)
func TestUpgrade_AnUpgradeThatCantKeepTheOldKeyKeepsItsKeyCopyForAnotherCopyThatPutItBack(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	oldKey := legacyKeyOf(t, dir)
	defer oldKey.Zero()

	var ran atomic.Bool
	b := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterWrite{vaultFS: retiredWriteFails{f}, name: retiredFile, then: func(vaultFS) {
			if !ran.CompareAndSwap(false, true) {
				return
			}
			x, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10))
			if err != nil {
				t.Errorf("the other copy's Open: %v", err)
				return
			}
			if !x.keys.vault.PostQuantum() {
				t.Error("setup: the other copy didn't put B's key in vlt.age")
			}
			x.Close()
			<-x.Closed()
		}}
	}))
	if b.keys.vault.PostQuantum() {
		t.Fatal("setup: B committed; the scenario needs it to abandon")
	}
	b.Close()
	<-b.Closed()

	if !exists(t, filepath.Join(dir, keyCopyFile)) {
		t.Fatalf("%s was removed although vlt.age holds the key it copies", keyCopyFile)
	}
	revert(t, dir, oldKey, internalPass, true)
	s := openAt(t, dir)
	assertReadable(t, s, "a")
}
