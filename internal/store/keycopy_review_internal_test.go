package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// firstKeySwapFails fails the first replacement of vlt.age (the upgrade's
// commit) as a lost reply does, without the rename having been made, and
// lets every later one through.
type firstKeySwapFails struct {
	vaultFS
	failed *atomic.Bool
}

func (f firstKeySwapFails) WriteFileAtomic(name string, data []byte) error {
	if name == keyFile && f.failed.CompareAndSwap(false, true) {
		return uncertainWriteError{err: errors.New("injected: connection lost")}
	}
	return f.vaultFS.WriteFileAtomic(name, data)
}

// opensWith reports whether passphrase opens the vault in dir, and if it
// does, whether the Store reports the upgrade undone. The Store is closed
// before it returns.
func opensWith(t *testing.T, dir, passphrase string) (opened, undone bool) {
	t.Helper()
	s, err := Open(context.Background(), dir, passphrase, quiet(), WithWorkFactor(10))
	if err != nil {
		if !errors.Is(err, ErrWrongPassphrase) {
			t.Fatalf("Open with %q: %v", passphrase, err)
		}
		return false, false
	}
	undone = s.UpgradeUndone()
	s.Close()
	<-s.Closed()
	return true, undone
}

// An upgrade whose commit may have failed leaves the new key in
// vlt.keycopy.age, wrapped to the passphrase, and the Store on the X25519
// key. A passphrase change by that Store (or any copy on the X25519 key)
// must not leave the old passphrase opening the vault through that file,
// nor make the new one report an undone upgrade.
func TestChangePassphrase_AfterACommitThatMayHaveFailedTheOldPassphraseOpensNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	var failed atomic.Bool
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return firstKeySwapFails{vaultFS: f, failed: &failed} }))
	if s.id.PostQuantum() {
		t.Fatal("the upgrade committed although vlt.age couldn't be replaced")
	}
	if !exists(t, filepath.Join(dir, keyCopyFile)) {
		t.Fatalf("the failed commit left no %s; the scenario needs one", keyCopyFile)
	}

	const newPass = "the-new-passphrase"
	err := s.ChangePassphrase(context.Background(), internalPass, newPass)
	s.Close()
	<-s.Closed()

	switch ChangeOf(err) {
	case Changed:
		if opened, undone := opensWith(t, dir, newPass); !opened || undone {
			t.Errorf("the new passphrase: opened %v, reported undone %v; want it to open the vault, not undone", opened, undone)
		}
		if opened, _ := opensWith(t, dir, internalPass); opened {
			t.Error("ChangePassphrase returned nil, but the old passphrase still opens the vault (through vlt.keycopy.age)")
		}
	case Unchanged:
		if opened, _ := opensWith(t, dir, newPass); opened {
			t.Error("ChangePassphrase returned Unchanged, but the new passphrase opens the vault")
		}
	default:
		t.Fatalf("ChangePassphrase = %v; want nil or Unchanged", err)
	}
}

// An older copy changed the passphrase while putting the old key back after
// the commit, and goes on saving with it; vlt.retired.age is lost (as
// holdKeyCopy allows for). Unlocking with the passphrase from before
// writes vlt.keycopy.age over vlt.age, the only file left holding the
// old key, so what the older copy saved can never be read again.
func TestOpen_RecoveringWithTheEarlierPassphraseKeepsTheOldKeyWhenTheRetiredFileIsLost(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	const theirPass = "their-new-passphrase"
	revert(t, dir, oldKey, theirPass, false)
	writeSecretsTo(t, dir, oldKey, "d")
	if err := os.Remove(filepath.Join(dir, retiredFile)); err != nil {
		t.Fatal(err)
	}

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
		t.Error(`"d", saved by the older copy with the old key, is readable with neither passphrase: the old key was overwritten in vlt.age`)
	}
}

// Two copies of this version both take the lock (two computers with the
// same name). A passes its check of vlt.age (step 2); B, whose Open removed
// A's claim as stale, commits its own upgrade; then A writes vlt.retired.age
// over B's, keeping the old key for A's new key, which A abandons. B's
// vault no longer has the old key, so what A (and older copies) go on
// saving with it can never be read again.
func TestUpgrade_AnAbandonedCommitDoesntReplaceTheOldKeyAnotherCopysUpgradeKept(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	oldKey := legacyKeyOf(t, dir)
	defer oldKey.Zero()

	var reads atomic.Int32
	a := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterRead{vaultFS: f, name: keyFile, then: func(vaultFS) {
			if reads.Add(1) != 2 { // the first is open's; the second, step 2's check
				return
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
		t.Fatal("both copies committed an upgrade")
	}
	// A, on the old key, saves as it goes on; an older copy would too.
	if err := a.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "d", Group: "work", Value: "pw-d"}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	<-a.Closed()

	fresh := openAt(t, dir)
	if !fresh.id.PostQuantum() {
		t.Fatal("the vault isn't on the other copy's post-quantum key")
	}
	if fresh.retired == nil {
		t.Errorf("%s no longer opens with the vault key: the abandoned commit replaced it", retiredFile)
	} else if mustPublicKey(t, fresh.retired) != mustPublicKey(t, oldKey) {
		t.Errorf("%s holds another key than the old one", retiredFile)
	}
	if _, err := fresh.Get(context.Background(), "d", "work"); err != nil {
		t.Errorf(`"d", saved with the old key, is unreadable: %v`, err)
	}
}
