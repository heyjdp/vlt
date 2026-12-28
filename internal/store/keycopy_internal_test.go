package store

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/heyjdp/vlt/internal/crypto"
)

// upgradedVault writes a format-2 vault with secrets "a" and "b", upgrades
// it with this version, adds "c" on the new key, and returns its folder and
// its old X25519 key, as an older copy of vlt holds it.
func upgradedVault(t *testing.T) (string, *crypto.Identity) {
	t.Helper()
	dir := t.TempDir()
	writeFormat2(t, dir, "a", "b")
	oldKey := legacyKeyOf(t, dir)
	s := openAt(t, dir)
	if !s.keys.vault.PostQuantum() {
		t.Fatal("the vault was not upgraded")
	}
	if err := s.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "c", Group: "work", Value: "pw-c"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	<-s.Closed()
	return dir, oldKey
}

// revert puts oldKey back in vlt.age, wrapped to passphrase, as an older
// copy of vlt in the middle of writing vlt.age during the commit does; with
// marker, it also writes vlt.json format 2, as an older copy finishing a
// format-1 migration does.
func revert(t *testing.T, dir string, oldKey *crypto.Identity, passphrase string, marker bool) {
	t.Helper()
	wrapped, err := crypto.WrapIdentity(passphrase, oldKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, keyFile), wrapped, 0o600); err != nil {
		t.Fatal(err)
	}
	if marker {
		if err := os.WriteFile(filepath.Join(dir, formatFile), []byte(`{"format":2}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

func TestUpgrade_KeepsACopyOfTheNewKeyForGood(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	keyCopy := filepath.Join(dir, keyCopyFile)
	if !bytes.Equal(fileBytes(t, keyCopy), fileBytes(t, filepath.Join(dir, keyFile))) {
		t.Fatalf("%s is not a copy of vlt.age", keyCopyFile)
	}

	// Later unlocks, holding the lock or not, keep it, and still cost one
	// scrypt.
	for _, elsewhere := range []bool{false, true} {
		if elsewhere {
			plantLockAt(t, dir, &LockInfo{Host: "laptop.local", PID: 4242, Token: "theirs"})
		}
		var derivations int
		s := openAt(t, dir, withKDFCounter(&derivations))
		assertReadable(t, s, "a", "b", "c")
		s.Close()
		<-s.Closed()
		if derivations != 1 {
			t.Errorf("unlocking (open elsewhere: %v) ran %d scrypt derivations; want 1", elsewhere, derivations)
		}
		if !bytes.Equal(fileBytes(t, keyCopy), fileBytes(t, filepath.Join(dir, keyFile))) {
			t.Errorf("after an unlock (open elsewhere: %v), %s is gone or no longer a copy of vlt.age", elsewhere, keyCopyFile)
		}
	}
}

func TestOpen_RecoversAnUpgradeAnOlderCopyUndidWithTheSamePassphrase(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	revert(t, dir, oldKey, internalPass, true)

	s := openAt(t, dir)
	assertReadable(t, s, "a", "b", "c")
	if !s.keys.vault.PostQuantum() {
		t.Fatal("the vault key is not the post-quantum one")
	}
	if s.UpgradeReport().Undone() {
		t.Error("a recovered upgrade is reported undone")
	}
	s.Close()
	<-s.Closed()
	assertPostQuantum(t, dir, []string{"work/a.age", "work/b.age", "work/c.age"})
	if !exists(t, filepath.Join(dir, keyCopyFile)) {
		t.Fatalf("the recovery removed %s", keyCopyFile)
	}
}

func TestOpen_ReadsAnUndoneUpgradeWhileOpenElsewhereAndWritesWithTheKeyInVltAge(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	revert(t, dir, oldKey, internalPass, true)
	reverted, err := os.ReadFile(filepath.Join(dir, keyFile))
	if err != nil {
		t.Fatal(err)
	}
	plantLockAt(t, dir, &LockInfo{Host: "laptop.local", PID: 4242, Token: "theirs"})

	s := openAt(t, dir)
	assertReadable(t, s, "a", "b", "c")
	if after, _ := os.ReadFile(filepath.Join(dir, keyFile)); !bytes.Equal(after, reverted) {
		t.Fatal("vlt.age was replaced without the lock")
	}
	// The copy holding the lock has the old key: what this one saves must
	// stay readable to it.
	if err := s.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "d", Group: "work", Value: "pw-d"}); err != nil {
		t.Fatal(err)
	}
	if got := stanzas(t, filepath.Join(dir, "work", "d.age")); len(got) != 1 || got[0] != "X25519" {
		t.Errorf("a secret saved without the lock is encrypted to %v; want the key in vlt.age", got)
	}
	var ce *ChangeError
	if err := s.ChangePassphrase(context.Background(), internalPass, "another"); !errors.As(err, &ce) || ce.Change != Unchanged {
		t.Errorf("ChangePassphrase = %v; want it refused, unchanged", err)
	}
	s.Close()
	<-s.Closed()

	if err := os.Remove(filepath.Join(dir, lockFile)); err != nil {
		t.Fatal(err)
	}
	again := openAt(t, dir)
	assertReadable(t, again, "a", "b", "c", "d")
	again.Close()
	<-again.Closed()
	assertPostQuantum(t, dir, []string{"work/a.age", "work/b.age", "work/c.age", "work/d.age"})
}

func TestOpen_AnUpgradeUndoneByAnOlderCopysPassphraseChangeIsReportedAndKept(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	revert(t, dir, oldKey, "their-new-passphrase", false)
	// The older copy goes on saving with the old key.
	writeSecretsTo(t, dir, oldKey, "d")
	keyCopy, err := os.ReadFile(filepath.Join(dir, keyCopyFile))
	if err != nil {
		t.Fatal(err)
	}

	s, err := Open(context.Background(), dir, "their-new-passphrase", quiet(), WithWorkFactor(10))
	if err != nil {
		t.Fatalf("the passphrase vlt.age now takes must open the vault: %v", err)
	}
	if !s.UpgradeReport().Undone() || s.UpgradeReport().Reason != UndoneOtherPassphrase {
		t.Errorf("Undone = %v, reason %d; want true, UndoneOtherPassphrase", s.UpgradeReport().Undone(), s.UpgradeReport().Reason)
	}
	assertReadable(t, s, "d")
	for _, name := range []string{"a", "b", "c"} {
		if _, err := s.Get(context.Background(), name, "work"); !errors.Is(err, ErrUpgradeUndone) {
			t.Errorf("Get %q, on the new key = %v; want ErrUpgradeUndone", name, err)
		}
	}
	var ce *ChangeError
	if err := s.ChangePassphrase(context.Background(), "their-new-passphrase", "another"); !errors.As(err, &ce) || ce.Change != Unchanged || !errors.Is(err, ErrUpgradeUndone) {
		t.Errorf("ChangePassphrase = %v; want ErrUpgradeUndone, unchanged", err)
	}
	s.Close()
	<-s.Closed()
	if after, _ := os.ReadFile(filepath.Join(dir, keyCopyFile)); !bytes.Equal(after, keyCopy) {
		t.Fatalf("%s changed; it is the only way back to the new key", keyCopyFile)
	}
	if m, _ := readMarker(localFS{root: dir}); m.Format != 3 {
		t.Errorf("vlt.json = %+v; want format 3 left as it was", m)
	}

	// The passphrase from before that change recovers everything.
	recovered := openAt(t, dir)
	assertReadable(t, recovered, "a", "b", "c", "d")
	if recovered.UpgradeReport().Undone() {
		t.Error("the recovered vault is still reported undone")
	}
	recovered.Close()
	<-recovered.Closed()
	assertPostQuantum(t, dir, []string{"work/a.age", "work/b.age", "work/c.age", "work/d.age"})
}

func TestOpen_AWrongPassphraseCostsOneScryptWithAKeyCopy(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	var derivations int
	_, err := Open(context.Background(), dir, "wrong", quiet(), WithWorkFactor(10), withKDFCounter(&derivations))
	if !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("Open = %v; want ErrWrongPassphrase", err)
	}
	if derivations != 1 {
		t.Errorf("a wrong passphrase ran %d scrypt derivations; want 1: %s is the same file as vlt.age", derivations, keyCopyFile)
	}
}

func TestOpen_AnUpgradeStoppedAfterKeepingItsKeysIsFinishedWithThatKey(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a", "b")
	oldKey := legacyKeyOf(t, dir)

	// Steps 1 to 3 ran, then the upgrade stopped before its commit.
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
	for name, data := range map[string][]byte{migratingFile: wrapped, keyCopyFile: wrapped, retiredFile: retired} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := openAt(t, dir)
	if mustPublicKey(t, s.keys.vault) != mustPublicKey(t, newKey) {
		t.Fatal("the upgrade was not finished with the key it kept")
	}
	assertReadable(t, s, "a", "b")
	s.Close()
	<-s.Closed()
	assertPostQuantum(t, dir, rels)
}

func TestOpen_AnUndoneUpgradeWithAnotherOldKeyIsLeftAlone(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	keyCopy, err := os.ReadFile(filepath.Join(dir, keyCopyFile))
	if err != nil {
		t.Fatal(err)
	}
	// vlt.age now holds an X25519 key that is not the one the upgrade kept.
	other := legacyVaultKey(t)
	defer other.Zero()
	revert(t, dir, other, internalPass, true)

	s := openAt(t, dir)
	if s.keys.vault.PostQuantum() {
		t.Fatal("the upgrade was recovered over a key it didn't replace")
	}
	if s.UpgradeReport().Reason != UndoneOtherKey {
		t.Errorf("Reason = %d; want UndoneOtherKey", s.UpgradeReport().Reason)
	}
	s.Close()
	<-s.Closed()
	if after, _ := os.ReadFile(filepath.Join(dir, keyCopyFile)); !bytes.Equal(after, keyCopy) {
		t.Fatalf("%s changed", keyCopyFile)
	}
}

func TestChangePassphrase_MovesTheKeyCopyToTheNewPassphrase(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	s := openAt(t, dir)
	if err := s.ChangePassphrase(context.Background(), internalPass, "a-new-passphrase"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	<-s.Closed()
	data, err := os.ReadFile(filepath.Join(dir, keyCopyFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crypto.UnwrapIdentity(internalPass, data); err == nil {
		t.Fatalf("%s still opens with the old passphrase", keyCopyFile)
	}

	// An older copy now undoes the upgrade, with the passphrase it knew.
	revert(t, dir, oldKey, "a-new-passphrase", true)
	again, err := Open(context.Background(), dir, "a-new-passphrase", quiet(), WithWorkFactor(10))
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	assertReadable(t, again, "a", "b", "c")
}

func TestCopyTo_CarriesTheKeyCopy(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	s := openAt(t, dir)
	dest := filepath.Join(t.TempDir(), "moved")
	if err := s.CopyTo(context.Background(), dest); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(fileBytes(t, filepath.Join(dest, keyCopyFile)), fileBytes(t, filepath.Join(dir, keyCopyFile))) {
		t.Fatalf("CopyTo didn't carry %s", keyCopyFile)
	}
}

func TestExists_AFolderHoldingOnlyAKeyCopyIsAVault(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, keyCopyFile), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := Exists(context.Background(), dir); err != nil || !ok {
		t.Fatalf("Exists = %v, %v; want true", ok, err)
	}
}

// afterRead runs then once name has been read, as another copy of vlt
// acting at that moment would.
type afterRead struct {
	vaultFS
	name string
	then func(vaultFS)
}

func (f afterRead) ReadFile(name string) ([]byte, error) {
	data, err := f.vaultFS.ReadFile(name)
	if name == f.name {
		f.then(f.vaultFS)
	}
	return data, err
}

// afterExclusive runs then once name has been written exclusively.
type afterExclusive struct {
	vaultFS
	name string
	then func(vaultFS)
}

func (f afterExclusive) WriteFileExclusive(name string, data []byte) error {
	err := f.vaultFS.WriteFileExclusive(name, data)
	if name == f.name {
		f.then(f.vaultFS)
	}
	return err
}

func TestOpen_DoesntPutAnUpgradeBackOverAVltAgeThatChangedSinceUnlock(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	revert(t, dir, oldKey, internalPass, true)
	// After this Store read the vault, an older copy changes the passphrase.
	theirs, err := crypto.WrapIdentity("their-passphrase", oldKey, 10)
	if err != nil {
		t.Fatal(err)
	}

	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterRead{vaultFS: f, name: retiredFile, then: func(f vaultFS) {
			if err := f.WriteFileAtomic(keyFile, theirs); err != nil {
				t.Error(err)
			}
		}}
	}))
	if got := fileBytes(t, filepath.Join(dir, keyFile)); !bytes.Equal(got, theirs) {
		t.Fatal("the upgrade was put back over the older copy's vlt.age")
	}
	if s.keys.vault.PostQuantum() {
		t.Error("the Store holds the new key, which vlt.age doesn't")
	}
	assertReadable(t, s, "a", "b", "c")
}

func TestUpgrade_AbandonsItsCommitIfTheKeyCopyIsReplacedJustBefore(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	before := fileBytes(t, filepath.Join(dir, keyFile))
	theirs := []byte("another upgrade's key")

	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterExclusive{vaultFS: f, name: keyCopyFile, then: func(f vaultFS) {
			if err := f.WriteFileAtomic(keyCopyFile, theirs); err != nil {
				t.Error(err)
			}
		}}
	}))
	assertNotUpgraded(t, s, dir, before)
	if got := fileBytes(t, filepath.Join(dir, keyCopyFile)); !bytes.Equal(got, theirs) {
		t.Errorf("the other upgrade's %s was removed or replaced", keyCopyFile)
	}
	assertReadable(t, s, "a")
}

func TestOpen_RecoversAnUndoneUpgradeWhoseRetiredKeyWasLost(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	revert(t, dir, oldKey, internalPass, true)
	writeSecretsTo(t, dir, oldKey, "d")
	if err := os.Remove(filepath.Join(dir, retiredFile)); err != nil {
		t.Fatal(err)
	}

	s := openAt(t, dir)
	assertReadable(t, s, "a", "b", "c", "d")
	if s.UpgradeReport().Undone() {
		t.Error("an upgrade that could be put back is reported undone")
	}
	s.Close()
	<-s.Closed()
	assertPostQuantum(t, dir, []string{"work/a.age", "work/b.age", "work/c.age", "work/d.age"})
	assertRetiredHolds(t, dir, oldKey)
}

// keySwapUncertain fails replacing vlt.age as a lost reply does, without
// the rename having been made.
type keySwapUncertain struct{ vaultFS }

func (f keySwapUncertain) WriteFileAtomic(name string, data []byte) error {
	if name == keyFile {
		return uncertainWriteError{err: errors.New("injected: connection lost")}
	}
	return f.vaultFS.WriteFileAtomic(name, data)
}

func TestUpgrade_AKeySwapThatMayHaveFailedKeepsTheNewKeyForTheNextUnlock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a")
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return keySwapUncertain{f} }))
	if s.keys.vault.PostQuantum() {
		t.Fatal("the upgrade committed although vlt.age couldn't be replaced")
	}
	s.Close()
	<-s.Closed()
	kept, err := crypto.UnwrapIdentity(internalPass, fileBytes(t, filepath.Join(dir, keyCopyFile)))
	if err != nil {
		t.Fatalf("%s doesn't hold the new key: %v", keyCopyFile, err)
	}
	defer kept.Zero()

	again := openAt(t, dir)
	if mustPublicKey(t, again.keys.vault) != mustPublicKey(t, kept) {
		t.Error("the next unlock didn't finish the upgrade with the key it kept")
	}
	assertReadable(t, again, "a")
	again.Close()
	<-again.Closed()
	assertPostQuantum(t, dir, rels)
}

// An upgrade whose commit failed keeps its key copy: the Store on the
// X25519 key refuses a passphrase change, which the key copy's passphrase
// would undo, and the next unlock finishes the upgrade.
func TestUpgrade_AKeySwapThatFailedLeavesItsKeyCopyAndBlocksAPassphraseChangeUntilFinished(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	var failed atomic.Bool
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return keySwapFailsOnce{vaultFS: f, failed: &failed} }))
	if s.keys.vault.PostQuantum() {
		t.Fatal("the upgrade committed although vlt.age couldn't be replaced")
	}
	if err := s.ChangePassphrase(context.Background(), internalPass, "a-new-passphrase"); ChangeOf(err) != Unchanged || !errors.Is(err, errUpgradeUnderway) {
		t.Fatalf("ChangePassphrase = %v; want errUpgradeUnderway, unchanged", err)
	}
	s.Close()
	<-s.Closed()

	again := openAt(t, dir)
	if !again.keys.vault.PostQuantum() {
		t.Fatal("the next unlock didn't finish the upgrade")
	}
	if err := again.ChangePassphrase(context.Background(), internalPass, "a-new-passphrase"); err != nil {
		t.Fatalf("ChangePassphrase after the upgrade = %v", err)
	}
}

// keySwapFailsOnce fails the first replacement of vlt.age, surely, and
// lets every later one through.
type keySwapFailsOnce struct {
	vaultFS
	failed *atomic.Bool
}

func (f keySwapFailsOnce) WriteFileAtomic(name string, data []byte) error {
	if name == keyFile && f.failed.CompareAndSwap(false, true) {
		return errors.New("disk full")
	}
	return f.vaultFS.WriteFileAtomic(name, data)
}

func TestGet_SaysTheUpgradeWasUndoneForASecretOnTheOldKeyItCantRead(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	revert(t, dir, oldKey, "their-passphrase", false)
	writeSecretsTo(t, dir, oldKey, "d")
	if err := os.Remove(filepath.Join(dir, retiredFile)); err != nil {
		t.Fatal(err)
	}

	s := openAt(t, dir)
	if !s.UpgradeReport().Undone() || s.UpgradeReport().Reason != UndoneNoRetiredKey {
		t.Errorf("Undone = %v, reason %d; want true, UndoneNoRetiredKey", s.UpgradeReport().Undone(), s.UpgradeReport().Reason)
	}
	assertReadable(t, s, "a", "b", "c")
	if _, err := s.Get(context.Background(), "d", "work"); !errors.Is(err, ErrUpgradeUndone) {
		t.Errorf("Get on the old key = %v; want ErrUpgradeUndone", err)
	}
}

// Unlocked with the passphrase from before an older copy's change, while
// the copy holding the lock keeps the upgrade from being put back, the
// Store can't tell which key vlt.age holds, so it saves nothing.
func TestOpen_WithTheEarlierPassphraseSavesNothingUntilTheUpgradeIsBack(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	revert(t, dir, oldKey, "their-passphrase", false)
	plantLockAt(t, dir, &LockInfo{Host: "laptop.local", PID: 4242, Token: "theirs"})

	s := openAt(t, dir)
	assertReadable(t, s, "a", "b", "c")
	err := s.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "d", Group: "work", Value: "pw-d"})
	if !errors.Is(err, errRestorePending) {
		t.Errorf("Create = %v; want errRestorePending: which key vlt.age holds isn't known", err)
	}
}

// Another copy abandoning its upgrade may remove the key copy between this
// Store reading it and putting the upgrade back; the key copy is written
// again beside the restored vlt.age.
func TestOpen_PuttingAnUpgradeBackKeepsAKeyCopyRemovedMeanwhile(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	revert(t, dir, oldKey, internalPass, true)

	// After this Store read the key copy, another copy abandoning its own
	// upgrade removes it.
	var removed atomic.Bool
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterRead{vaultFS: f, name: retiredFile, then: func(f vaultFS) {
			if err := f.Remove(keyCopyFile); err == nil {
				removed.Store(true)
			}
		}}
	}))
	if !removed.Load() {
		t.Fatal("the key copy was never removed; the scenario needs it to be")
	}
	assertReadable(t, s, "a", "b", "c")
	if !bytes.Equal(fileBytes(t, filepath.Join(dir, keyCopyFile)), fileBytes(t, filepath.Join(dir, keyFile))) {
		t.Errorf("the upgrade was put back without a key copy beside it")
	}
}

func TestUpgradeReport_ReasonIsNotUndoneOnceTheUpgradeIsPutBack(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	revert(t, dir, oldKey, internalPass, true)
	s := openAt(t, dir)
	if s.UpgradeReport().Undone() || s.UpgradeReport().Reason != NotUndone {
		t.Errorf("Undone = %v, reason %d; want false, NotUndone", s.UpgradeReport().Undone(), s.UpgradeReport().Reason)
	}
}
