package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/heyjdp/vlt/internal/crypto"
)

// unconfirmedStuck refuses every write and removal of vlt.unconfirmed.age,
// as a server that drops the connection right after vlt.age is replaced.
type unconfirmedStuck struct{ vaultFS }

func (f unconfirmedStuck) WriteFileAtomic(name string, data []byte) error {
	if name == unconfirmedFile {
		return errors.New("injected: write refused")
	}
	return f.vaultFS.WriteFileAtomic(name, data)
}

func (f unconfirmedStuck) Remove(name string) error {
	if name == unconfirmedFile {
		return errors.New("injected: remove refused")
	}
	return f.vaultFS.Remove(name)
}

// A passphrase change that can neither move nor remove
// vlt.unconfirmed.age is refused, unchanged: the old passphrase would still
// open that file.
func TestChangePassphrase_IsRefusedWhenTheUnconfirmedKeyCantBeMovedOrRemoved(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return unconfirmedStuck{f} }))
	err := s.ChangePassphrase(context.Background(), internalPass, "new-passphrase")
	if ChangeOf(err) != Unchanged {
		t.Fatalf("ChangePassphrase = %v; want it refused, unchanged", err)
	}
	s.Close()
	<-s.Closed()

	if _, err := Open(context.Background(), dir, "new-passphrase", quiet(), WithWorkFactor(10)); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("Open with the refused passphrase = %v; want ErrWrongPassphrase", err)
	}
	again := openAt(t, dir)
	assertReadable(t, again, "a", "b", "c")
}

// A passphrase change cut short after moving vlt.unconfirmed.age and
// before replacing vlt.age is finished by the next unlock with the new
// passphrase; the old one never undoes it.
func TestOpen_FinishesAPassphraseChangeCutShortBetweenItsTwoFiles(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	key, err := crypto.UnwrapIdentity(internalPass, fileBytes(t, filepath.Join(dir, unconfirmedFile)))
	if err != nil {
		t.Fatal(err)
	}
	defer key.Zero()
	moved, err := crypto.WrapIdentity("new-passphrase", key, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, unconfirmedFile), moved, 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := Open(context.Background(), dir, "new-passphrase", quiet(), WithWorkFactor(10))
	if err != nil {
		t.Fatalf("the new passphrase must open the vault: %v", err)
	}
	assertReadable(t, s, "a", "b", "c")
	s.Close()
	<-s.Closed()
	if _, err := crypto.UnwrapIdentity("new-passphrase", fileBytes(t, filepath.Join(dir, keyFile))); err != nil {
		t.Errorf("vlt.age doesn't take the new passphrase: %v", err)
	}
	if _, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10)); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("Open with the old passphrase = %v; want ErrWrongPassphrase", err)
	}
}

// Unlocked with the passphrase from before an older copy's change, without
// vlt.retired.age and while another copy holds the lock, the Store doesn't
// have the X25519 key vlt.age holds: it reads, but refuses to save what the
// copy holding the lock couldn't read.
func TestOpen_RefusesSavesItCouldntMakeReadableToTheKeyInVltAge(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	revert(t, dir, oldKey, "their-passphrase", false)
	if err := os.Remove(filepath.Join(dir, retiredFile)); err != nil {
		t.Fatal(err)
	}
	plantLockAt(t, dir, &LockInfo{Host: "laptop.local", PID: 4242, Token: "theirs"})

	s := openAt(t, dir)
	assertReadable(t, s, "a", "b", "c")
	err := s.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "d", Group: "work", Value: "pw-d"})
	if !errors.Is(err, errRestorePending) {
		t.Errorf("Create = %v; want errRestorePending", err)
	}
	if exists(t, filepath.Join(dir, "work", "d.age")) {
		t.Error("a secret was saved with a key vlt.age doesn't hold")
	}
}

// commitDuringChange simulates another copy of this version committing an
// upgrade right after ChangePassphrase's last check of vlt.age, then saving
// a secret with the new key.
type commitDuringChange struct {
	vaultFS
	reads  *int
	commit func()
}

func (f commitDuringChange) ReadFile(name string) ([]byte, error) {
	data, err := f.vaultFS.ReadFile(name)
	if name == keyFile {
		*f.reads++
		if *f.reads == 3 { // 1: Open; 2: ChangePassphrase's read; 3: its unchanged check
			f.commit()
		}
	}
	return data, err
}

// A copy of this version still on the X25519 key (no lock) changing the
// passphrase while another copy commits the upgrade must leave
// vlt.unconfirmed.age alone: it is then the only file holding the
// post-quantum key, which secrets were already saved with.
func TestChangePassphrase_OnTheOldKeyLeavesAnotherCopysUnconfirmedKeyAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	oldKey := legacyKeyOf(t, dir)
	plantLockAt(t, dir, &LockInfo{Host: "laptop.local", PID: 4242, Token: "theirs"})

	newKey, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	defer newKey.Zero()
	wrapped, err := crypto.WrapIdentity(internalPass, newKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	retired, err := crypto.WrapIdentityToKey(newKey, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return commitDuringChange{vaultFS: f, reads: &reads, commit: func() {
			for name, data := range map[string][]byte{retiredFile: retired, unconfirmedFile: wrapped, keyFile: wrapped} {
				if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
					t.Error(err)
				}
			}
			writeSecretsTo(t, dir, newKey, "c") // the upgrading copy saves with the new key
		}}
	}))
	if s.id.PostQuantum() {
		t.Fatal("setup: this Store should be on the X25519 key")
	}
	err = s.ChangePassphrase(context.Background(), internalPass, "new-passphrase")
	t.Logf("ChangePassphrase = %v", err)
	s.Close()
	<-s.Closed()

	want := mustPublicKey(t, newKey)
	found := false
	for _, name := range []string{keyFile, unconfirmedFile} {
		for _, pass := range []string{internalPass, "new-passphrase"} {
			if id, err := crypto.UnwrapIdentity(pass, fileBytes(t, filepath.Join(dir, name))); err == nil {
				if mustPublicKey(t, id) == want {
					found = true
				}
				id.Zero()
			}
		}
	}
	if !found {
		t.Error("the committed post-quantum key is in neither vlt.age nor vlt.unconfirmed.age: secret c is lost")
	}
}

// formatWriteFails refuses every write of vlt.json.
type formatWriteFails struct{ vaultFS }

func (f formatWriteFails) WriteFileAtomic(name string, data []byte) error {
	if name == formatFile {
		return errors.New("injected: vlt.json write refused")
	}
	return f.vaultFS.WriteFileAtomic(name, data)
}

// An upgrade whose vlt.json write fails records no commit time; the next
// unlock records one rather than confirming at once, so a late write by an
// older copy is still recovered.
func TestOpen_AnUpgradeWhoseTimeWasntRecordedStillWaitsBeforeConfirming(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	oldKey := legacyKeyOf(t, dir)
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return formatWriteFails{f} }))
	if !s.id.PostQuantum() {
		t.Fatal("setup: not upgraded")
	}
	if err := s.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "c", Group: "work", Value: "pw-c"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	<-s.Closed()

	again := openAt(t, dir) // seconds later, not an hour
	again.Close()
	<-again.Closed()
	if !exists(t, filepath.Join(dir, unconfirmedFile)) {
		t.Errorf("an unlock straight after the upgrade removed %s", unconfirmedFile)
	}

	// The older copy's write lands now.
	revert(t, dir, oldKey, internalPass, true)
	after := openAt(t, dir)
	if _, err := after.Get(context.Background(), "c", "work"); err != nil {
		t.Errorf("secret saved with the new key is lost: %v", err)
	}
}
