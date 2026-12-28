package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// beforeExclusive runs then once, just before name is written
// exclusively: for vlt.keycopy.age, the moment between an upgrade's check
// that vlt.age is unchanged (step 2) and its key copy (step 3).
type beforeExclusive struct {
	vaultFS
	name string
	done *atomic.Bool
	then func()
}

func (f beforeExclusive) WriteFileExclusive(name string, data []byte) error {
	if name == f.name && f.done.CompareAndSwap(false, true) {
		f.then()
	}
	return f.vaultFS.WriteFileExclusive(name, data)
}

// changeDuringAbandonedUpgrade sets up the race: B, a copy of this
// version on the vault's X25519 key, opened while a third copy held the
// lock (so B doesn't hold it); that copy quits; A unlocks, takes the lock
// and upgrades. Between A's step-2 check and its key copy, B changes the
// passphrase from internalPass to newPass in full: moveKeyCopy and the
// re-check after the write both find no key copy, so B returns nil. A then
// writes its key copy, under internalPass, finds vlt.age changed and
// abandons. It returns the folder and B's ChangePassphrase error.
func changeDuringAbandonedUpgrade(t *testing.T, newPass string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	writeFormat2(t, dir, "a", "b")
	plantLockAt(t, dir, &LockInfo{Host: "other.local", PID: 4242, Token: "theirs"})
	b := openAt(t, dir)
	if b.keys.vault.PostQuantum() || b.holdsLock() {
		t.Fatal("setup: B upgraded or holds the lock")
	}
	if err := os.Remove(filepath.Join(dir, lockFile)); err != nil {
		t.Fatal(err)
	}

	var done atomic.Bool
	var changeErr error
	a, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10),
		withFS(func(f vaultFS) vaultFS {
			return beforeExclusive{vaultFS: f, name: keyCopyFile, done: &done, then: func() {
				changeErr = b.ChangePassphrase(context.Background(), internalPass, newPass)
			}}
		}))
	if err != nil {
		t.Fatal(err)
	}
	if !done.Load() {
		t.Fatal("setup: A never wrote a key copy")
	}
	if a.keys.vault.PostQuantum() {
		t.Fatal("setup: A committed although vlt.age changed")
	}
	a.Close()
	<-a.Closed()
	b.Close()
	<-b.Closed()
	return dir, changeErr
}

// B's ChangePassphrase returned nil, so the passphrase it replaced must
// open nothing: A's abandoned key copy, under that passphrase, would let it
// open the vault and undo B's change. A never wrote vlt.age, and vlt.age
// holds neither the key A unlocked with nor A's, so A removes its copy.
func TestChangeThatReturnedNilIsntUndoneByAnAbandonedUpgradesKeyCopy(t *testing.T) {
	t.Parallel()
	const newPass = "b-new-passphrase"
	dir, changeErr := changeDuringAbandonedUpgrade(t, newPass)
	if changeErr != nil {
		t.Fatalf("B's change didn't return nil (%v): not this interleaving", changeErr)
	}

	if s, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10)); !errors.Is(err, ErrWrongPassphrase) {
		if s != nil {
			s.Close()
			<-s.Closed()
		}
		t.Errorf("Open with the passphrase B's ChangePassphrase replaced (and returned nil) = %v; want ErrWrongPassphrase", err)
	}
}

// The same state, unlocked with the passphrase B set (the one the user was
// told is now the vault's): the upgrade isn't reported undone, and the
// vault upgrades.
func TestNewPassphraseAfterAbandonedUpgradeIsntStuck(t *testing.T) {
	t.Parallel()
	const newPass = "b-new-passphrase"
	dir, changeErr := changeDuringAbandonedUpgrade(t, newPass)
	if changeErr != nil {
		t.Fatalf("B's change didn't return nil (%v): not this interleaving", changeErr)
	}

	for range 2 { // and at the next unlock too
		s, err := Open(context.Background(), dir, newPass, quiet(), WithWorkFactor(10))
		if err != nil {
			t.Fatalf("Open with the new passphrase: %v", err)
		}
		assertReadable(t, s, "a", "b")
		if !s.keys.vault.PostQuantum() {
			t.Error("the vault wasn't upgraded")
		}
		if s.UpgradeReport().Undone() {
			t.Errorf("Undone with reason %v, though no upgrade committed and every secret is readable", s.UpgradeReport().Reason)
		}
		if err := s.ChangePassphrase(context.Background(), newPass, "third-passphrase"); err != nil {
			t.Errorf("ChangePassphrase = %v; the user can't change the passphrase", err)
		} else if err := s.ChangePassphrase(context.Background(), "third-passphrase", newPass); err != nil {
			t.Fatal(err)
		}
		s.Close()
		<-s.Closed()
	}
}

// A move of a format-2 vault, opened while another copy held the lock (so
// not upgraded), is cut short; the next unlock, holding the lock, upgrades
// the vault, which rewrites vlt.json (format 3) and every secret. Moving
// again to the same folder is ErrStaleCopy, which tells the user the folder
// holds an unfinished copy of this vault that can be deleted: its vlt.json
// differs, but its secrets are this vault's.
func TestMoveCutShortBeforeAnUpgradeIsAStaleCopy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a", "b")
	plantLockAt(t, dir, &LockInfo{Host: "other.local", PID: 4242, Token: "theirs"})
	before := openAt(t, dir)
	if before.keys.vault.PostQuantum() {
		t.Fatal("setup: upgraded while the lock was held elsewhere")
	}
	dest := interruptedCopy(t, before)
	before.Close()
	<-before.Closed()
	if err := os.Remove(filepath.Join(dir, lockFile)); err != nil {
		t.Fatal(err)
	}

	after := openAt(t, dir)
	if !after.keys.vault.PostQuantum() {
		t.Fatal("setup: not upgraded")
	}
	err := after.CopyTo(context.Background(), dest)
	if !errors.Is(err, ErrStaleCopy) {
		t.Errorf("CopyTo = %v; want ErrStaleCopy (the folder holds only this vault's outdated copy)", err)
	}
}

// An upgrade's key copy is written exclusively; where hard links aren't
// available (an SFTP server without the hardlink extension, a FAT or SMB
// folder) that falls back to O_EXCL create-then-write (createExclusive,
// writeNew), so a crash or lost connection mid-write leaves the file empty
// or cut short, and the upgrade is abandoned. Such a key copy holds no key
// and must not be taken for another passphrase's, which would leave the
// vault reported undone at every unlock: the Store holding the lock
// replaces it, and the vault upgrades.
func TestACutShortKeyCopyDoesntLeaveTheVaultStuck(t *testing.T) {
	t.Parallel()
	for name, contents := range map[string][]byte{
		"empty":     {},
		"cut short": []byte("age-encryption.org/v1\n-> scrypt "),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeFormat2(t, dir, "a", "b")
			if err := os.WriteFile(filepath.Join(dir, keyCopyFile), contents, 0o600); err != nil {
				t.Fatal(err)
			}

			s := openAt(t, dir)
			assertReadable(t, s, "a", "b")
			if s.UpgradeReport().Undone() {
				t.Errorf("Undone (reason %v) for a key copy that holds no key; no upgrade committed", s.UpgradeReport().Reason)
			}
			if err := s.ChangePassphrase(context.Background(), internalPass, "next-passphrase"); err != nil {
				t.Errorf("ChangePassphrase = %v; want the change made", err)
			}
		})
	}
}
