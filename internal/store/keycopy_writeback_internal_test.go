package store

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// beforeSecondExclusive runs then just before the second exclusive
// write of name (an abandoned upgrade writing its key copy back), as
// another copy of vlt acting at that moment would.
type beforeSecondExclusive struct {
	vaultFS
	name   string
	writes *atomic.Int32
	then   func()
}

func (f beforeSecondExclusive) WriteFileExclusive(name string, data []byte) error {
	if name == f.name && f.writes.Add(1) == 2 {
		f.then()
	}
	return f.vaultFS.WriteFileExclusive(name, data)
}

// As TestUpgrade_AnAbandonedCommitKeepsTheKeyCopyWhenAnotherCopyPutsItInVltAgeAfterTheCheck,
// but after B's re-check sees its key in vlt.age and before B writes the key
// copy back, a third copy Y, unlocked on the post-quantum key X put back,
// changes the passphrase: moveKeyCopy finds no key copy (B removed it), so
// Y rewraps only vlt.age, and ChangePassphrase returns nil. B's exclusive
// write then succeeds and recreates vlt.keycopy.age under the OLD
// passphrase, which opens the vault again through openKeyCopy and puts the
// upgrade back under itself, undoing Y's change (invariant 3). The
// check-then-write in abandon is not one step, so it cannot be made safe
// by ordering alone.
func TestUpgrade_AnAbandonedCommitsKeyCopyWriteBackNeverRevivesTheOldPassphrase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")

	const newPass = "y-new-passphrase"
	var restored, changed atomic.Bool
	var writes atomic.Int32
	b := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		inner := beforeRemove{vaultFS: retiredWriteRefused{f}, name: keyCopyFile, then: func(vaultFS) {
			if !restored.CompareAndSwap(false, true) {
				return
			}
			x, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10))
			if err != nil {
				t.Errorf("X's Open: %v", err)
				return
			}
			if !x.id.PostQuantum() {
				t.Error("X didn't put B's key in vlt.age; the scenario needs it to")
			}
			x.Close()
			<-x.Closed()
		}}
		return beforeSecondExclusive{vaultFS: inner, name: keyCopyFile, writes: &writes, then: func() {
			y, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10))
			if err != nil {
				t.Errorf("Y's Open: %v", err)
				return
			}
			defer func() { y.Close(); <-y.Closed() }()
			if err := y.ChangePassphrase(context.Background(), internalPass, newPass); err != nil {
				t.Errorf("Y's ChangePassphrase: %v", err)
				return
			}
			changed.Store(true)
		}}
	}))
	if b.id.PostQuantum() {
		t.Fatal("setup: B committed; the scenario needs it to abandon")
	}
	b.Close()
	<-b.Closed()
	if !restored.Load() || !changed.Load() {
		t.Fatalf("setup: X put the key back %v, Y changed the passphrase %v; the scenario needs both", restored.Load(), changed.Load())
	}

	if opened, _ := opensWith(t, dir, internalPass); opened {
		t.Error("Y's ChangePassphrase returned nil, but the old passphrase opens the vault again (B wrote vlt.keycopy.age back under it)")
	}
}

// crypto.Unwraps' doc, and e6dd2c3's message, say a file cut short after
// its header passes the check. age.Decrypt also reads the 16-byte stream
// nonce from the body, so a file cut within its first 16 body bytes fails
// as "failed to read nonce", is taken for a secret on another X25519 key,
// and blocks putting the upgrade back at every unlock, with the undone
// dialog. Only *age.NoIdentityMatchError means "not a recipient".
func TestOpen_AFileCutShortJustAfterItsHeaderDoesntStopTheUpgradeBeingPutBack(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	defer oldKey.Zero()
	revert(t, dir, oldKey, "their-new-passphrase", false)
	writeSecretsTo(t, dir, oldKey, "d", "broken")
	broken := filepath.Join(dir, "work", "broken.age")
	data, err := os.ReadFile(broken)
	if err != nil {
		t.Fatal(err)
	}
	// The header ends with the line "--- <mac>\n".
	macLine := bytes.Index(data, []byte("\n---"))
	if macLine < 0 {
		t.Fatal("setup: no header end")
	}
	end := bytes.IndexByte(data[macLine+1:], '\n')
	if end < 0 {
		t.Fatal("setup: no header end")
	}
	cut := macLine + 1 + end + 1 + 8 // eight of the nonce's sixteen bytes
	if err := os.WriteFile(broken, data[:cut], 0o600); err != nil {
		t.Fatal(err)
	}

	s := openAt(t, dir) // the passphrase from before the older copy's change
	putBack, undone := s.id.PostQuantum(), s.UpgradeUndone()
	s.Close()
	<-s.Closed()
	if !putBack || undone {
		t.Errorf("upgrade put back %v, reported undone %v; want it put back: the retired key unwraps the cut file's header", putBack, undone)
	}
}
