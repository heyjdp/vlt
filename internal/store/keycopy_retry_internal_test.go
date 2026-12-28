package store

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// A check openKeyCopy's Store can't make (a secret it can't read, a group
// it can't list) is not taken for a secret on another X25519 key: the
// upgrade is not put back, nor reported undone, and the next unlock with
// the same passphrase checks again and puts it back. (Killed mutants: an
// unreadable file or group returned as the blocking file; the error branch
// setting s.keys.undone.)
func TestOpen_WithTheEarlierPassphraseRetriesACheckItCouldntMake(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		wrap func(vaultFS, *atomic.Int32) vaultFS
	}{
		{"a secret can't be read", func(f vaultFS, n *atomic.Int32) vaultFS {
			return readFails{vaultFS: f, name: "work/a.age", tries: n}
		}},
		{"its group can't be listed", func(f vaultFS, n *atomic.Int32) vaultFS {
			return readDirFails{vaultFS: f, name: "work", tries: n}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir, oldKey := upgradedVault(t)
			defer oldKey.Zero()
			// The older copy put back the retired key itself: once checked,
			// nothing stops the upgrade being put back.
			revert(t, dir, oldKey, "their-new-passphrase", false)
			keyBefore := fileBytes(t, filepath.Join(dir, keyFile))

			var tries atomic.Int32
			s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return tc.wrap(f, &tries) }))
			putBack, undone := s.keys.vault.PostQuantum(), s.UpgradeReport().Undone()
			s.Close()
			<-s.Closed()
			if tries.Load() == 0 {
				t.Fatal("setup: the injected failure never ran")
			}
			if putBack {
				t.Error("the upgrade was put back although a secret couldn't be checked")
			}
			if undone {
				t.Error("Undone = true; want false: no secret was found on another key, the check is retried")
			}
			if !bytes.Equal(keyBefore, fileBytes(t, filepath.Join(dir, keyFile))) {
				t.Error("vlt.age was replaced although a secret couldn't be checked")
			}

			again := openAt(t, dir)
			if !again.keys.vault.PostQuantum() || again.UpgradeReport().Undone() {
				t.Errorf("the next unlock: upgrade put back %v, reported undone %v; want it put back",
					again.keys.vault.PostQuantum(), again.UpgradeReport().Undone())
			}
			assertReadable(t, again, "a", "b", "c")
		})
	}
}

// An unlock cancelled while openKeyCopy's Store checks which keys the
// secrets are on fails with the context's error, and leaves vlt.age as it
// was; the next unlock puts the upgrade back. (Killed mutants:
// restoreUpgrade, or upgradeKey, dropping the context's error; the check
// not stopping at a cancelled context.)
func TestOpen_ACancelledUnlockStopsTheCheckBeforeTheUpgradeIsPutBack(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	defer oldKey.Zero()
	revert(t, dir, oldKey, "their-new-passphrase", false)
	keyBefore := fileBytes(t, filepath.Join(dir, keyFile))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var cancelled atomic.Bool
	s, err := Open(ctx, dir, internalPass, quiet(), WithWorkFactor(10), withFS(func(f vaultFS) vaultFS {
		// The first secret read is the check's: Open reads none before it.
		return afterRead{vaultFS: f, name: "work/a.age", then: func(vaultFS) {
			if cancelled.CompareAndSwap(false, true) {
				cancel()
			}
		}}
	}))
	if s != nil {
		s.Close()
		<-s.Closed()
	}
	if !cancelled.Load() {
		t.Fatal("setup: the check never read a secret")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Open with a context cancelled during the check = %v; want context.Canceled", err)
	}
	if !bytes.Equal(keyBefore, fileBytes(t, filepath.Join(dir, keyFile))) {
		t.Error("vlt.age was replaced by an unlock cancelled during the check")
	}

	again := openAt(t, dir)
	if !again.keys.vault.PostQuantum() || again.UpgradeReport().Undone() {
		t.Errorf("the next unlock: upgrade put back %v, reported undone %v; want it put back",
			again.keys.vault.PostQuantum(), again.UpgradeReport().Undone())
	}
}
