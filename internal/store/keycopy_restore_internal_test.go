package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// An older copy changed the passphrase while putting the old key back after
// the upgrade, and saved "d" with that key. The vault also holds one damaged
// file encrypted to an X25519 key (a sync conflict cut it short): its header
// is intact, its body truncated. Unlocking with the passphrase from before
// the older copy's change, holding the lock, goes through openKeyCopy; then
// retiredReadsEverything fails on the damaged file, as it would on a file
// no key reads, and the upgrade is never put back, at this unlock or any
// later one, while the user is told an older copy undid the upgrade and
// vlt.retired.age is missing (neither holds). rewriteFile leaves the same
// file alone as "another vault's file, or damaged"; the check needs to as
// well, e.g. by asking only that the retired key unwraps each X25519 file's
// header.
func TestOpen_ADamagedFileDoesntStopTheUpgradeBeingPutBackForever(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	defer oldKey.Zero()
	const theirPass = "their-new-passphrase"
	revert(t, dir, oldKey, theirPass, false)
	writeSecretsTo(t, dir, oldKey, "d", "broken")
	broken := filepath.Join(dir, "work", "broken.age")
	data, err := os.ReadFile(broken)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(broken, data[:len(data)-8], 0o600); err != nil {
		t.Fatal(err)
	}

	for unlock := 1; unlock <= 2; unlock++ {
		s := openAt(t, dir) // the passphrase from before the older copy's change
		putBack, undone := s.id.PostQuantum(), s.UpgradeUndone()
		s.Close()
		<-s.Closed()
		if !putBack || undone {
			t.Fatalf("unlock %d with the earlier passphrase, holding the lock: upgrade put back %v, reported undone %v; "+
				"want it put back, since the retired key reads every readable X25519 secret", unlock, putBack, undone)
		}
	}
}

// beforeRemove runs then just before name is removed, as another copy of
// vlt acting at that moment would.
type beforeRemove struct {
	vaultFS
	name string
	then func(vaultFS)
}

func (f beforeRemove) Remove(name string) error {
	if name == f.name {
		f.then(f.vaultFS)
	}
	return f.vaultFS.Remove(name)
}

// retiredWriteRefused refuses every write of vlt.retired.age, certainly.
type retiredWriteRefused struct{ vaultFS }

func (f retiredWriteRefused) WriteFileAtomic(name string, data []byte) error {
	if name == retiredFile {
		return errors.New("injected: permission denied")
	}
	return f.vaultFS.WriteFileAtomic(name, data)
}

// Two copies of this version both take the lock (two computers with the
// same name). B's upgrade kept its key copy, then can't keep the old key
// and abandons. Its abandon checks that vlt.age doesn't hold B's key; just
// after that check X unlocks, takes B's key copy for an undone upgrade's,
// puts B's key in vlt.age, finds the key copy still there (so its new
// exclusive write keeps it), and rewrites the secrets to B's key. Then B
// removes the key copy. The fix's check and its remove are not one step,
// so the key copy meant to be kept for good is gone, and an older copy's
// write in flight that puts the old key back loses every rewritten secret.
// Re-checking vlt.age after the remove, and writing the key copy back
// (exclusively) if it now holds B's key, closes the window.
func TestUpgrade_AnAbandonedCommitKeepsTheKeyCopyWhenAnotherCopyPutsItInVltAgeAfterTheCheck(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	oldKey := legacyKeyOf(t, dir)
	defer oldKey.Zero()

	var ran atomic.Bool
	b := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return beforeRemove{vaultFS: retiredWriteRefused{f}, name: keyCopyFile, then: func(vaultFS) {
			if !ran.CompareAndSwap(false, true) {
				return
			}
			x, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10))
			if err != nil {
				t.Errorf("the other copy's Open: %v", err)
				return
			}
			if !x.id.PostQuantum() {
				t.Error("the other copy didn't put B's key in vlt.age; the scenario needs it to")
			}
			x.Close()
			<-x.Closed()
		}}
	}))
	if b.id.PostQuantum() {
		t.Fatal("B committed; the scenario needs it to abandon")
	}
	if !ran.Load() {
		t.Fatal("B never removed its key copy; the scenario needs it to try")
	}
	b.Close()
	<-b.Closed()

	if !exists(t, filepath.Join(dir, keyCopyFile)) {
		t.Errorf("%s was removed although vlt.age holds the key it copies", keyCopyFile)
	}
	revert(t, dir, oldKey, internalPass, true)
	s := openAt(t, dir)
	if _, err := s.Get(context.Background(), "a", "work"); err != nil {
		t.Errorf(`"a", rewritten to the post-quantum key, is unreadable after an older copy's write: %v`, err)
	}
}

// r7StatFailsAfterUpgrade lets an upgrade by another copy of vlt commit at
// the first stat of vlt.keycopy.age (moveKeyCopy's), and fails every later
// stat of it as a lost connection does.
type r7StatFailsAfterUpgrade struct {
	vaultFS
	armed *atomic.Bool
	stats *atomic.Int32
	then  func()
}

func (f r7StatFailsAfterUpgrade) Stat(name string) (fs.FileInfo, error) {
	if name != keyCopyFile || !f.armed.Load() {
		return f.vaultFS.Stat(name)
	}
	if f.stats.Add(1) > 1 {
		return nil, errors.New("injected: connection lost")
	}
	info, err := f.vaultFS.Stat(name)
	f.then()
	return info, err
}

// As TestChangePassphrase_OnTheOldKeyNeverReturnsNilOverAnUpgradeCommittedMeanwhile,
// but the stat that is to find the key copy after vlt.age is replaced fails
// (a server that stops answering): changePassphrase checks only err == nil,
// so a stat that fails reads as "no key copy" and ChangePassphrase returns
// nil, while the old passphrase opens the vault through the key copy and
// puts its key back. Any error but fs.ErrNotExist must be MaybeChanged.
func TestChangePassphrase_OnTheOldKeyIsUncertainWhenTheKeyCopyCantBeStated(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	plantLockAt(t, dir, &LockInfo{Host: "laptop.local", PID: 4242, Token: "theirs"})

	var armed atomic.Bool
	var stats atomic.Int32
	a := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return r7StatFailsAfterUpgrade{vaultFS: f, armed: &armed, stats: &stats, then: func() {
			if err := os.Remove(filepath.Join(dir, lockFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Error(err)
			}
			b, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10))
			if err != nil {
				t.Errorf("the other copy's Open: %v", err)
				return
			}
			if !b.id.PostQuantum() {
				t.Error("the other copy didn't upgrade; the scenario needs it to")
			}
			b.Close()
			<-b.Closed()
		}}
	}))
	if a.id.PostQuantum() {
		t.Fatal("A upgraded; the scenario needs it on the X25519 key")
	}

	const newPass = "the-new-passphrase"
	armed.Store(true)
	err := a.ChangePassphrase(context.Background(), internalPass, newPass)
	a.Close()
	<-a.Closed()
	if stats.Load() < 2 {
		t.Fatalf("vlt.keycopy.age was stat'ed %d times; the scenario needs the check after the write", stats.Load())
	}
	if ChangeOf(err) != Changed {
		return // reported, as it should be
	}
	if opened, _ := opensWith(t, dir, internalPass); opened {
		t.Error("ChangePassphrase returned nil, but the old passphrase still opens the vault (through vlt.keycopy.age)")
	}
}
