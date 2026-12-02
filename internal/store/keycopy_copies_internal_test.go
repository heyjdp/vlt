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

// afterStat runs then once name has been stat'ed, as another copy of vlt
// acting at that moment would.
type afterStat struct {
	vaultFS
	name string
	then func(vaultFS)
}

func (f afterStat) Stat(name string) (fs.FileInfo, error) {
	info, err := f.vaultFS.Stat(name)
	if name == f.name {
		f.then(f.vaultFS)
	}
	return info, err
}

// Two copies of this version both take the lock (two computers with the
// same name). B's upgrade has kept its key copy and the old key; X then
// unlocks, finds the X25519 key in vlt.age with B's key copy beside it,
// takes it for an upgrade an older copy undid, and puts B's key in vlt.age
// (removing B's claim as stale), and rewrites the secrets to it. B's check
// before its commit sees its claim gone and abandons, removing
// vlt.keycopy.age, which still holds exactly what B wrote: but vlt.age now
// holds that key. The key copy, meant to be kept for good, is gone, and an
// older copy's write already in flight then puts the old key back over the
// only file holding the new key: every secret X rewrote is lost.
func TestUpgrade_AnAbandonedCommitKeepsTheKeyCopyAnotherCopyPutInVltAge(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	oldKey := legacyKeyOf(t, dir)
	defer oldKey.Zero()

	var ran atomic.Bool
	b := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterWrite{vaultFS: f, name: retiredFile, then: func(vaultFS) {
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
	b.Close()
	<-b.Closed()

	if !exists(t, filepath.Join(dir, keyCopyFile)) {
		t.Errorf("%s was removed although vlt.age holds the key it copies", keyCopyFile)
	}

	// An older copy's write, in flight since before, puts the old key back.
	revert(t, dir, oldKey, internalPass, true)
	s := openAt(t, dir)
	if _, err := s.Get(context.Background(), "a", "work"); err != nil {
		t.Errorf(`"a", rewritten to the post-quantum key, is unreadable after an older copy's write: %v`, err)
	}
}

// An older copy finished a format-1 migration with another X25519 key than
// the one the upgrade retired (the case holdKeyCopy guards with sameKey),
// changed the passphrase, and saved "d" with that key. Unlocking with the
// passphrase from before goes through openKeyCopy, which can't open
// vlt.age and so never checks which key it holds, and writes the key copy
// over it: vlt.age was the only file holding that key, so "d" is lost.
func TestOpen_RecoveringWithTheEarlierPassphraseDoesntOverwriteAnotherX25519Key(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	other := legacyVaultKey(t)
	defer other.Zero()
	const theirPass = "their-new-passphrase"
	revert(t, dir, other, theirPass, false)
	writeSecretsTo(t, dir, other, "d")

	s := openAt(t, dir) // the passphrase from before the older copy's change
	s.Close()
	<-s.Closed()

	readable := false
	for _, pass := range []string{internalPass, theirPass} {
		st, err := Open(context.Background(), dir, pass, quiet(), WithWorkFactor(10))
		if err != nil {
			continue
		}
		if _, err := st.Get(context.Background(), "d", "work"); err == nil {
			readable = true
		}
		st.Close()
		<-st.Closed()
	}
	if !readable {
		t.Error(`"d", saved with the X25519 key in vlt.age, is readable with neither passphrase: the key copy was written over the only file holding that key`)
	}
}

// A Store on the X25519 key, opened while another copy held the lock,
// changes the passphrase. It checks vlt.age, then finds no key copy; just
// then a copy of this version (which took the lock meanwhile) upgrades the
// vault; then the change writes the X25519 key, under the new passphrase,
// over the upgrade's commit. ChangePassphrase returns nil, yet the old
// passphrase opens the vault (through vlt.keycopy.age) and puts its key
// back, and the new one reports the upgrade undone with the rewritten
// secrets unreadable.
func TestChangePassphrase_OnTheOldKeyNeverReturnsNilOverAnUpgradeCommittedMeanwhile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	plantLockAt(t, dir, &LockInfo{Host: "laptop.local", PID: 4242, Token: "theirs"})

	var armed atomic.Bool
	a := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterStat{vaultFS: f, name: keyCopyFile, then: func(vaultFS) {
			if !armed.CompareAndSwap(true, false) {
				return
			}
			// The other holder closed; a copy of this version takes the
			// lock and upgrades.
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
	if armed.Load() {
		t.Fatal("the other copy's upgrade never ran")
	}
	if ChangeOf(err) == MaybeChanged && errors.Is(err, ErrUpgradedMeanwhile) {
		return // reported, as it should be
	}
	t.Errorf("ChangePassphrase = %v; want ErrUpgradedMeanwhile, maybe changed", err)
	if opened, undone := opensWith(t, dir, newPass); !opened || undone {
		t.Errorf("ChangePassphrase returned nil, but the new passphrase: opened %v, reported the upgrade undone %v", opened, undone)
	}
	if opened, _ := opensWith(t, dir, internalPass); opened {
		t.Error("ChangePassphrase returned nil, but the old passphrase still opens the vault (through vlt.keycopy.age)")
	}
}
