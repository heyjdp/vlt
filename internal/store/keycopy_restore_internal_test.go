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
// the older copy's change, holding the lock, goes through openKeyCopy; the
// check before putting the upgrade back must not take the damaged file,
// which no key reads, for a secret on another key, or the upgrade is never
// put back, at this unlock or any later one. rewriteFile leaves the same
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
		putBack, undone := s.keys.vault.PostQuantum(), s.UpgradeReport().Undone()
		s.Close()
		<-s.Closed()
		if !putBack || undone {
			t.Fatalf("unlock %d with the earlier passphrase, holding the lock: upgrade put back %v, reported undone %v; "+
				"want it put back, since the retired key reads every readable X25519 secret", unlock, putBack, undone)
		}
	}
}

// statFailsAfterUpgrade lets an upgrade by another copy of vlt commit at
// the first stat of vlt.keycopy.age (moveKeyCopy's), and fails every later
// stat of it as a lost connection does.
type statFailsAfterUpgrade struct {
	vaultFS
	armed *atomic.Bool
	stats *atomic.Int32
	then  func()
}

func (f statFailsAfterUpgrade) Stat(name string) (fs.FileInfo, error) {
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
		return statFailsAfterUpgrade{vaultFS: f, armed: &armed, stats: &stats, then: func() {
			if err := os.Remove(filepath.Join(dir, lockFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Error(err)
			}
			b, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10))
			if err != nil {
				t.Errorf("the other copy's Open: %v", err)
				return
			}
			if !b.keys.vault.PostQuantum() {
				t.Error("the other copy didn't upgrade; the scenario needs it to")
			}
			b.Close()
			<-b.Closed()
		}}
	}))
	if a.keys.vault.PostQuantum() {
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
	if ChangeOf(err) != MaybeChanged || !errors.Is(err, ErrUpgradedMeanwhile) {
		t.Errorf("ChangePassphrase = %v; want ErrUpgradedMeanwhile, maybe changed", err)
	}
}
