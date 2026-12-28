package store

import (
	"bytes"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/heyjdp/vlt/internal/crypto"
)

// An abandoned upgrade removes its key copy only while it still holds what
// the upgrade wrote: here another copy changes vlt.age to another key and
// replaces vlt.keycopy.age with its own just after the upgrade's exclusive
// write, so the upgrade abandons, and the key copy, now the other copy's,
// stays. (Mutant: abandon without `s.unchanged(keyCopyFile, wrapped)`.)
func TestUpgrade_AnAbandonedCommitLeavesAKeyCopyAnotherCopyReplaced(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	oldKey := legacyKeyOf(t, dir)
	defer oldKey.Zero()
	changed, err := crypto.WrapIdentity("their-passphrase", oldKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	theirKey, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	defer theirKey.Zero()
	theirs, err := crypto.WrapIdentity("their-passphrase", theirKey, 10)
	if err != nil {
		t.Fatal(err)
	}

	var writes atomic.Int32
	var ran atomic.Bool
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return keyCopyHooks{vaultFS: f, writes: &writes, afterFirst: func(f vaultFS, _ []byte) {
			ran.Store(true)
			if err := f.WriteFileAtomic(keyFile, changed); err != nil {
				t.Error(err)
			}
			if err := f.WriteFileAtomic(keyCopyFile, theirs); err != nil {
				t.Error(err)
			}
		}}
	}))
	if !ran.Load() {
		t.Fatal("setup: the upgrade never wrote its key copy")
	}
	if s.keys.vault.PostQuantum() {
		t.Fatal("setup: the upgrade committed; the scenario needs it abandoned")
	}
	if !bytes.Equal(fileBytes(t, filepath.Join(dir, keyCopyFile)), theirs) {
		t.Errorf("%s, which another copy replaced, was removed or overwritten", keyCopyFile)
	}
}

// lostReplyThenReverted lands the write of vlt.age, then, before the reply,
// has an older copy put the old key back (under the same passphrase, new
// bytes), and reports the write failed: a lost reply with a revert behind
// it.
type lostReplyThenReverted struct {
	vaultFS
	revert []byte
	ran    *atomic.Bool
}

func (f lostReplyThenReverted) WriteFileAtomic(name string, data []byte) error {
	if name != keyFile || !f.ran.CompareAndSwap(false, true) {
		return f.vaultFS.WriteFileAtomic(name, data)
	}
	if err := f.vaultFS.WriteFileAtomic(name, data); err != nil {
		return err
	}
	if err := f.vaultFS.WriteFileAtomic(name, f.revert); err != nil {
		return err
	}
	return errors.New("injected: connection lost")
}

// Once an upgrade has sent its key to vlt.age, the write may have landed
// (a lost reply) and been read by other copies before an older copy put
// the old key back: the abandoned upgrade keeps its key copy, and the next
// unlock puts the upgrade back with it. (Mutant: abandon ignoring
// sentKey.)
func TestUpgrade_AnUpgradeWhoseVltAgeWriteMayHaveLandedKeepsItsKeyCopy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a", "b")
	oldKey := legacyKeyOf(t, dir)
	defer oldKey.Zero()
	reverted, err := crypto.WrapIdentity(internalPass, oldKey, 10)
	if err != nil {
		t.Fatal(err)
	}

	var ran atomic.Bool
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return lostReplyThenReverted{vaultFS: f, revert: reverted, ran: &ran}
	}))
	if !ran.Load() {
		t.Fatal("setup: the upgrade never wrote vlt.age")
	}
	if s.keys.vault.PostQuantum() {
		t.Fatal("setup: the upgrade committed; the scenario needs it abandoned")
	}
	s.Close()
	<-s.Closed()
	if !exists(t, filepath.Join(dir, keyCopyFile)) {
		t.Fatalf("%s was removed although the upgrade's write of vlt.age may have landed", keyCopyFile)
	}

	again := openAt(t, dir)
	if !again.keys.vault.PostQuantum() || again.UpgradeReport().Undone() {
		t.Errorf("the next unlock: post-quantum %v, reported undone %v; want the upgrade put back", again.keys.vault.PostQuantum(), again.UpgradeReport().Undone())
	}
	assertReadable(t, again, "a", "b")
}
