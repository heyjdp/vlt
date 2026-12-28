package store

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// withForeignSecret builds the vault openKeyCopy guards: an older copy
// put another X25519 key than the retired one in vlt.age, under
// theirPass, and saved "d" with it. vlt.age is the only file holding that
// key. It returns the folder and vlt.age's bytes.
func withForeignSecret(t *testing.T, theirPass string) (dir string, keyBefore []byte) {
	t.Helper()
	dir, oldKey := upgradedVault(t)
	oldKey.Zero()
	other := legacyVaultKey(t)
	defer other.Zero()
	revert(t, dir, other, theirPass, false)
	writeSecretsTo(t, dir, other, "d")
	return dir, fileBytes(t, filepath.Join(dir, keyFile))
}

// assertForeignSecretKept checks that vlt.age still holds keyBefore and
// that theirPass still reads "d".
func assertForeignSecretKept(t *testing.T, dir, theirPass string, keyBefore []byte) {
	t.Helper()
	if !bytes.Equal(keyBefore, fileBytes(t, filepath.Join(dir, keyFile))) {
		t.Fatal("vlt.age, the only file holding the key \"d\" is on, was replaced")
	}
	s, err := Open(context.Background(), dir, theirPass, quiet(), WithWorkFactor(10))
	if err != nil {
		t.Fatalf("Open with the older copy's passphrase: %v", err)
	}
	t.Cleanup(s.Close)
	assertReadable(t, s, "d")
}

// Unlocked with the passphrase from before an older copy's change, and
// holding the lock, the Store puts the upgrade back and is then on the
// post-quantum key: it saves again, to that key. (Killed mutant: seal
// refusing on oldKeyUnverified alone, which outlives the put-back.)
func TestOpen_WithTheEarlierPassphraseSavesOnceTheUpgradeIsBack(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	defer oldKey.Zero()
	revert(t, dir, oldKey, "their-passphrase", false)

	s := openAt(t, dir)
	if !s.keys.vault.PostQuantum() || s.UpgradeReport().Undone() {
		t.Fatalf("setup: upgrade put back %v, reported undone %v; want it put back", s.keys.vault.PostQuantum(), s.UpgradeReport().Undone())
	}
	if err := s.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "d", Group: "work", Value: "pw-d"}); err != nil {
		t.Fatalf("Create after the upgrade was put back = %v; want it saved", err)
	}
	if got := stanzas(t, filepath.Join(dir, "work", "d.age")); len(got) != 1 || got[0] != "mlkem768x25519" {
		t.Errorf("d is encrypted to %v; want only mlkem768x25519", got)
	}
	s.Close()
	<-s.Closed()

	again := openAt(t, dir)
	assertReadable(t, again, "a", "b", "c", "d")
}

// When openKeyCopy's Store finds a secret its retired key can't read, it
// leaves vlt.age alone, and says so: the upgrade is reported undone, and a
// passphrase change is refused as ErrUpgradeUndone, not as a put-back
// still pending. (Killed mutant: not setting s.keys.undone on that refusal.)
func TestOpen_WithTheEarlierPassphraseReportsTheUpgradeUndoneOverAnotherX25519Key(t *testing.T) {
	t.Parallel()
	const theirPass = "their-new-passphrase"
	dir, keyBefore := withForeignSecret(t, theirPass)

	s := openAt(t, dir)
	if s.keys.vault.PostQuantum() {
		t.Fatal("the upgrade was put back over another X25519 key")
	}
	if !s.UpgradeReport().Undone() {
		t.Error("Undone = false; want true: the upgrade can't be put back")
	}
	if got := s.UpgradeReport().BlockedBy; got == "" || !strings.HasPrefix(got, "work/") {
		t.Errorf("BlockedBy = %q; want the secret file on the other key", got)
	}
	if err := s.ChangePassphrase(context.Background(), internalPass, "a-new-passphrase"); !errors.Is(err, ErrUpgradeUndone) || ChangeOf(err) != Unchanged {
		t.Errorf("ChangePassphrase = %v; want ErrUpgradeUndone, unchanged", err)
	}
	s.Close()
	<-s.Closed()
	assertForeignSecretKept(t, dir, theirPass, keyBefore)
}

// readFails fails every ReadFile of name, counting the attempts.
type readFails struct {
	vaultFS
	name  string
	tries *atomic.Int32
}

func (f readFails) ReadFile(name string) ([]byte, error) {
	if name == f.name {
		f.tries.Add(1)
		return nil, errors.New("injected: permission denied")
	}
	return f.vaultFS.ReadFile(name)
}

// readDirFails fails every ReadDir of name, counting the attempts.
type readDirFails struct {
	vaultFS
	name  string
	tries *atomic.Int32
}

func (f readDirFails) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == f.name {
		f.tries.Add(1)
		return nil, errors.New("injected: permission denied")
	}
	return f.vaultFS.ReadDir(name)
}

// A secret openKeyCopy's Store can't read (or a group it can't list)
// while checking which X25519 keys the vault's secrets are on is not
// taken for one on the retired key: vlt.age may hold the key it is on.
// (Killed mutants: skipping an unreadable file; a listing error counted
// as "everything read".)
func TestOpen_WithTheEarlierPassphraseDoesntPutTheUpgradeBackOverSecretsItCouldntCheck(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		wrap func(vaultFS, *atomic.Int32) vaultFS
	}{
		{"the secret can't be read", func(f vaultFS, n *atomic.Int32) vaultFS {
			return readFails{vaultFS: f, name: "work/d.age", tries: n}
		}},
		{"its group can't be listed", func(f vaultFS, n *atomic.Int32) vaultFS {
			return readDirFails{vaultFS: f, name: "work", tries: n}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const theirPass = "their-new-passphrase"
			dir, keyBefore := withForeignSecret(t, theirPass)

			var tries atomic.Int32
			s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return tc.wrap(f, &tries) }))
			putBack := s.keys.vault.PostQuantum()
			s.Close()
			<-s.Closed()
			if tries.Load() == 0 {
				t.Fatal("setup: the injected failure never ran")
			}
			if putBack {
				t.Error("the upgrade was put back although a secret couldn't be checked")
			}
			assertForeignSecretKept(t, dir, theirPass, keyBefore)
		})
	}
}

// When vlt.age opens with the passphrase and holds the retired key
// (holdKeyCopy, not openKeyCopy), the upgrade is put back even if some
// X25519 file is on a key that is in neither file (another vault's, say):
// putting the upgrade back loses nothing more. (Killed mutant: checking
// every X25519 secret on this path too.)
func TestOpen_PutsAVerifiedUpgradeBackDespiteASecretOnAForeignX25519Key(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	defer oldKey.Zero()
	revert(t, dir, oldKey, internalPass, true)
	foreign := legacyVaultKey(t)
	defer foreign.Zero()
	writeSecretsTo(t, dir, foreign, "z")

	s := openAt(t, dir)
	if !s.keys.vault.PostQuantum() || s.UpgradeReport().Undone() {
		t.Errorf("upgrade put back %v, reported undone %v; want it put back", s.keys.vault.PostQuantum(), s.UpgradeReport().Undone())
	}
	assertReadable(t, s, "a", "b", "c")
}

// The same race as
// TestChangePassphrase_OnTheOldKeyNeverReturnsNilOverAnUpgradeCommittedMeanwhile,
// asserting that it ran and that the change is reported MaybeChanged:
// vlt.age has been replaced, so Unchanged would be untrue. (Killed mutant:
// the re-check after writing vlt.age returning a certain error.)
func TestChangePassphrase_OnTheOldKeyReportsMaybeChangedOverAnUpgradeCommittedMeanwhile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	plantLockAt(t, dir, &LockInfo{Host: "laptop.local", PID: 4242, Token: "theirs"})

	var armed, upgraded atomic.Bool
	a := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterStat{vaultFS: f, name: keyCopyFile, then: func(vaultFS) {
			if !armed.CompareAndSwap(true, false) {
				return
			}
			if err := os.Remove(filepath.Join(dir, lockFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Error(err)
			}
			b, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10))
			if err != nil {
				t.Errorf("the other copy's Open: %v", err)
				return
			}
			upgraded.Store(b.keys.vault.PostQuantum())
			b.Close()
			<-b.Closed()
		}}
	}))
	if a.keys.vault.PostQuantum() {
		t.Fatal("setup: A upgraded; the scenario needs it on the X25519 key")
	}

	armed.Store(true)
	err := a.ChangePassphrase(context.Background(), internalPass, "the-new-passphrase")
	a.Close()
	<-a.Closed()
	if !upgraded.Load() {
		t.Fatal("setup: the other copy's upgrade never ran")
	}
	if ChangeOf(err) != MaybeChanged {
		t.Errorf("ChangePassphrase = %v (%v); want MaybeChanged: vlt.age was replaced over the upgrade's commit", err, ChangeOf(err))
	}
}
