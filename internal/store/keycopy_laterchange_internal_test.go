package store

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

// keyFileReplacedHook runs then once, just after vlt.age is replaced: the
// moment between a passphrase change's write and its re-check of
// vlt.keycopy.age.
type keyFileReplacedHook struct {
	vaultFS
	done *atomic.Bool
	then func()
}

func (f keyFileReplacedHook) WriteFileAtomic(name string, data []byte) error {
	err := f.vaultFS.WriteFileAtomic(name, data)
	if err == nil && name == keyFile && f.done.CompareAndSwap(false, true) {
		f.then()
	}
	return err
}

// S, on the post-quantum key, changes the passphrase to passS. Just after
// S replaces vlt.age, another copy C unlocks with passS and changes it to
// passC (key copy, then vlt.age), and its ChangePassphrase returns nil.
// Nothing S does after its write may touch the key copy: passS, C's old
// passphrase, would then open it and undo C's change.
func TestChangePassphrase_ReCheckDoesntUndoAnotherCopysLaterChange(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	const passS, passC = "s-new-passphrase", "c-new-passphrase"

	var done, changed atomic.Bool
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return keyFileReplacedHook{vaultFS: f, done: &done, then: func() {
			c, err := Open(context.Background(), dir, passS, quiet(), WithWorkFactor(10))
			if err != nil {
				t.Errorf("C's Open: %v", err)
				return
			}
			defer func() { c.Close(); <-c.Closed() }()
			if err := c.ChangePassphrase(context.Background(), passS, passC); err != nil {
				t.Errorf("C's ChangePassphrase: %v", err)
				return
			}
			changed.Store(true)
		}}
	}))
	if !s.keys.vault.PostQuantum() {
		t.Fatal("setup: S isn't on the post-quantum key")
	}
	err := s.ChangePassphrase(context.Background(), internalPass, passS)
	s.Close()
	<-s.Closed()
	if !changed.Load() {
		t.Fatalf("setup: C's change didn't run (S's change: %v)", err)
	}

	if _, err := Open(context.Background(), dir, passS, quiet(), WithWorkFactor(10)); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("Open with passS, which C's ChangePassphrase replaced and returned nil = %v; want ErrWrongPassphrase", err)
	}
}
