package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/heyjdp/vlt/internal/crypto"
)

// keyCopyHooks runs afterFirst once the first exclusive write of the key
// copy has landed, refuses every later one, and runs afterRemove once the
// key copy has been removed: other copies acting at those moments.
type keyCopyHooks struct {
	vaultFS
	writes      *atomic.Int32
	afterFirst  func(f vaultFS, keyCopy []byte)
	afterRemove func(f vaultFS)
	refuseLater bool
}

func (f keyCopyHooks) WriteFileExclusive(name string, data []byte) error {
	if name != keyCopyFile {
		return f.vaultFS.WriteFileExclusive(name, data)
	}
	if f.writes.Add(1) > 1 && f.refuseLater {
		return errors.New("injected: write refused")
	}
	err := f.vaultFS.WriteFileExclusive(name, data)
	if err == nil && f.writes.Load() == 1 && f.afterFirst != nil {
		f.afterFirst(f.vaultFS, data)
	}
	return err
}

func (f keyCopyHooks) Remove(name string) error {
	err := f.vaultFS.Remove(name)
	if name == keyCopyFile && err == nil && f.afterRemove != nil {
		f.afterRemove(f.vaultFS)
	}
	return err
}

// Another copy puts this upgrade's key in vlt.age just after its key copy
// is written (taking it for an undone upgrade's), so the upgrade abandons:
// it must keep the key copy, without relying on writing it back.
func TestUpgrade_AnAbandonedCommitKeepsItsKeyCopyOnceItsKeyIsInVltAge(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	var writes atomic.Int32
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return keyCopyHooks{vaultFS: f, writes: &writes, refuseLater: true, afterFirst: func(f vaultFS, keyCopy []byte) {
			if err := f.WriteFileAtomic(keyFile, keyCopy); err != nil {
				t.Error(err)
			}
		}}
	}))
	if s.keys.vault.PostQuantum() {
		t.Fatal("setup: the upgrade committed; the scenario needs it abandoned")
	}
	if !bytes.Equal(fileBytes(t, filepath.Join(dir, keyCopyFile)), fileBytes(t, filepath.Join(dir, keyFile))) {
		t.Error("the key copy of the key now in vlt.age is gone")
	}
}

// An abandoned upgrade removes its key copy after another copy changed
// vlt.age, and then finds its key in vlt.age after all: it puts the copy
// back.
func TestUpgrade_AnAbandonedCommitPutsItsKeyCopyBackIfItsKeyTurnsUpInVltAge(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	oldKey := legacyKeyOf(t, dir)
	changed, err := crypto.WrapIdentity("their-passphrase", oldKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	var writes atomic.Int32
	var ours []byte
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return keyCopyHooks{
			vaultFS: f, writes: &writes,
			afterFirst: func(f vaultFS, keyCopy []byte) {
				ours = keyCopy
				if err := f.WriteFileAtomic(keyFile, changed); err != nil {
					t.Error(err)
				}
			},
			afterRemove: func(f vaultFS) {
				if err := f.WriteFileAtomic(keyFile, ours); err != nil {
					t.Error(err)
				}
			},
		}
	}))
	if s.keys.vault.PostQuantum() {
		t.Fatal("setup: the upgrade committed; the scenario needs it abandoned")
	}
	if writes.Load() < 2 {
		t.Fatal("setup: the key copy was never removed and written back")
	}
	if !bytes.Equal(fileBytes(t, filepath.Join(dir, keyCopyFile)), ours) {
		t.Error("the key copy of the key now in vlt.age wasn't put back")
	}
}

// A key copy whose work factor vlt refuses isn't damaged: it may be the
// only copy of the key, and is left alone.
func TestOpen_LeavesAKeyCopyWithTooHighAWorkFactorAlone(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	revert(t, dir, oldKey, internalPass, true)
	path := filepath.Join(dir, keyCopyFile)
	data := fileBytes(t, path)
	i := bytes.Index(data, []byte("\n-> scrypt "))
	end := i + 1 + bytes.IndexByte(data[i+1:], '\n')
	fields := bytes.Fields(data[i+1 : end])
	header := append(bytes.Join(fields[:len(fields)-1], []byte(" ")), []byte(" 40")...)
	tooHigh := append(append(append([]byte{}, data[:i+1]...), header...), data[end:]...)
	if err := os.WriteFile(path, tooHigh, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := crypto.UnwrapIdentity(internalPass, tooHigh); !errors.Is(err, crypto.ErrWorkFactorTooHigh) {
		t.Fatalf("setup: UnwrapIdentity = %v; want ErrWorkFactorTooHigh", err)
	}

	s := openAt(t, dir)
	s.Close()
	<-s.Closed()
	if !bytes.Equal(fileBytes(t, path), tooHigh) {
		t.Errorf("%s was replaced", keyCopyFile)
	}
}

// A damaged key copy replaced by another copy between this unlock reading
// it and the upgrade is left as that copy wrote it.
func TestUpgrade_DoesntRemoveAKeyCopyThatChangedSinceItWasFoundDamaged(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	if err := os.WriteFile(filepath.Join(dir, keyCopyFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	theirs := []byte("another copy's key copy")
	var replaced atomic.Bool
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterRead{vaultFS: f, name: keyCopyFile, then: func(f vaultFS) {
			if replaced.CompareAndSwap(false, true) {
				if err := f.WriteFileAtomic(keyCopyFile, theirs); err != nil {
					t.Error(err)
				}
			}
		}}
	}))
	if !replaced.Load() {
		t.Fatal("setup: the key copy was never read")
	}
	if s.keys.vault.PostQuantum() {
		t.Error("the upgrade went ahead over another copy's key copy")
	}
	if !bytes.Equal(fileBytes(t, filepath.Join(dir, keyCopyFile)), theirs) {
		t.Error("the key copy another copy wrote was removed or replaced")
	}
}

// A destination holding no secrets, only a vault-level file that differs
// from this vault's, may be another vault's: it is not this vault's
// unfinished copy.
func TestCopyTo_RefusesADestinationHoldingOnlyAnotherVaultsMarker(t *testing.T) {
	t.Parallel()
	s := openedVault(t)
	dest := t.TempDir()
	if err := os.WriteFile(filepath.Join(dest, formatFile), []byte(`{"format":2}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := s.CopyTo(context.Background(), dest)
	if !errors.Is(err, ErrVaultExists) || errors.Is(err, ErrStaleCopy) {
		t.Errorf("CopyTo = %v; want ErrVaultExists, not ErrStaleCopy", err)
	}
}

// keyCopyLandsButFails writes the key copy, then reports the write failed,
// as a lost reply does, and runs then.
type keyCopyLandsButFails struct {
	vaultFS
	then func(vaultFS)
}

func (f keyCopyLandsButFails) WriteFileExclusive(name string, data []byte) error {
	if name != keyCopyFile {
		return f.vaultFS.WriteFileExclusive(name, data)
	}
	if err := f.vaultFS.WriteFileExclusive(name, data); err != nil {
		return err
	}
	f.then(f.vaultFS)
	return uncertainWriteError{err: errors.New("injected: connection lost")}
}

// A key copy whose write landed though it reported an error is this
// upgrade's all the same: abandoned after another copy changed vlt.age, the
// upgrade removes it, so the passphrase vlt.age no longer takes opens
// nothing.
func TestUpgrade_AnAbandonedCommitRemovesAKeyCopyWhoseWriteReportedAnError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	oldKey := legacyKeyOf(t, dir)
	changed, err := crypto.WrapIdentity("their-passphrase", oldKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	var ran atomic.Bool
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return keyCopyLandsButFails{vaultFS: f, then: func(f vaultFS) {
			if err := f.WriteFileAtomic(keyFile, changed); err != nil {
				t.Error(err)
			}
			ran.Store(true)
		}}
	}))
	if !ran.Load() {
		t.Fatal("setup: the key copy was never written")
	}
	if s.keys.vault.PostQuantum() {
		t.Fatal("setup: the upgrade committed")
	}
	if exists(t, filepath.Join(dir, keyCopyFile)) {
		t.Errorf("%s, under the passphrase vlt.age no longer takes, was left", keyCopyFile)
	}
}
