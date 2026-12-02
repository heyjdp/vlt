package store

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/heyjdp/vlt/internal/crypto"
)

// withClock sets the time a Store reads (tests only).
func withClock(now func() time.Time) Option {
	return func(o *options) { o.now = now }
}

// laterBy returns a clock reading d after now.
func laterBy(d time.Duration) Option {
	return withClock(func() time.Time { return time.Now().UTC().Add(d) })
}

// upgradedVault writes a format-2 vault with secrets "a" and "b", upgrades
// it with this version, adds "c" on the new key, and returns its folder and
// its old X25519 key, as an older copy of vlt holds it.
func upgradedVault(t *testing.T) (string, *crypto.Identity) {
	t.Helper()
	dir := t.TempDir()
	writeFormat2(t, dir, "a", "b")
	oldKey := legacyKeyOf(t, dir)
	s := openAt(t, dir)
	if !s.id.PostQuantum() {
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

func TestUpgrade_KeepsTheNewKeyUnconfirmedUntilALaterUnlock(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	unconfirmed := filepath.Join(dir, unconfirmedFile)
	if !exists(t, unconfirmed) {
		t.Fatalf("the upgrade left no %s", unconfirmedFile)
	}
	if m, _ := readMarker(localFS{root: dir}); m.Upgraded == nil {
		t.Fatal("vlt.json does not record when the upgrade was made")
	}

	// A later unlock soon after leaves it: an older copy may still be
	// writing vlt.age.
	s := openAt(t, dir)
	s.Close()
	<-s.Closed()
	if !exists(t, unconfirmed) {
		t.Fatalf("an unlock straight after the upgrade removed %s", unconfirmedFile)
	}

	// Open elsewhere, an unlock later on leaves it too.
	plantLockAt(t, dir, &LockInfo{Host: "laptop.local", PID: 4242, Token: "theirs"})
	elsewhere := openAt(t, dir, laterBy(2*time.Hour))
	elsewhere.Close()
	<-elsewhere.Closed()
	if !exists(t, unconfirmed) {
		t.Fatalf("an unlock without the lock removed %s", unconfirmedFile)
	}
	if err := os.Remove(filepath.Join(dir, lockFile)); err != nil {
		t.Fatal(err)
	}

	// A later unlock, holding the lock, confirms it.
	var derivations int
	confirmed := openAt(t, dir, laterBy(2*time.Hour), withKDFCounter(&derivations))
	if exists(t, unconfirmed) {
		t.Fatalf("a later unlock left %s", unconfirmedFile)
	}
	if derivations != 1 {
		t.Errorf("the confirming unlock ran %d scrypt derivations; want 1", derivations)
	}
	if m, _ := readMarker(localFS{root: dir}); m.Upgraded != nil {
		t.Errorf("vlt.json still records the upgrade time: %+v", m)
	}
	assertReadable(t, confirmed, "a", "b", "c")
}

func TestOpen_RecoversAnUpgradeAnOlderCopyUndidWithTheSamePassphrase(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	revert(t, dir, oldKey, internalPass, true)

	s := openAt(t, dir)
	assertReadable(t, s, "a", "b", "c")
	if !s.id.PostQuantum() {
		t.Fatal("the vault key is not the post-quantum one")
	}
	if s.UpgradeUndone() {
		t.Error("a recovered upgrade is reported undone")
	}
	s.Close()
	<-s.Closed()
	assertPostQuantum(t, dir, []string{"work/a.age", "work/b.age", "work/c.age"})
	if !exists(t, filepath.Join(dir, unconfirmedFile)) {
		t.Fatalf("the recovery removed %s before a later unlock confirmed it", unconfirmedFile)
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
	unconfirmed, err := os.ReadFile(filepath.Join(dir, unconfirmedFile))
	if err != nil {
		t.Fatal(err)
	}

	s, err := Open(context.Background(), dir, "their-new-passphrase", quiet(), WithWorkFactor(10), laterBy(2*time.Hour))
	if err != nil {
		t.Fatalf("the passphrase vlt.age now takes must open the vault: %v", err)
	}
	if !s.UpgradeUndone() {
		t.Error("UpgradeUndone = false; want true")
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
	if after, _ := os.ReadFile(filepath.Join(dir, unconfirmedFile)); !bytes.Equal(after, unconfirmed) {
		t.Fatalf("%s changed; it is the only way back to the new key", unconfirmedFile)
	}
	if m, _ := readMarker(localFS{root: dir}); m.Format != 3 {
		t.Errorf("vlt.json = %+v; want format 3 left as it was", m)
	}

	// The passphrase from before that change recovers everything.
	recovered := openAt(t, dir)
	assertReadable(t, recovered, "a", "b", "c", "d")
	if recovered.UpgradeUndone() {
		t.Error("the recovered vault is still reported undone")
	}
	recovered.Close()
	<-recovered.Closed()
	assertPostQuantum(t, dir, []string{"work/a.age", "work/b.age", "work/c.age", "work/d.age"})
}

func TestOpen_WrongPassphraseIsStillWrongWithAnUnconfirmedKey(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	var derivations int
	_, err := Open(context.Background(), dir, "wrong", quiet(), WithWorkFactor(10), withKDFCounter(&derivations))
	if !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("Open = %v; want ErrWrongPassphrase", err)
	}
	if derivations != 2 {
		t.Errorf("a wrong passphrase ran %d scrypt derivations; want 2 (vlt.age, then %s)", derivations, unconfirmedFile)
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
	for name, data := range map[string][]byte{migratingFile: wrapped, unconfirmedFile: wrapped, retiredFile: retired} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := openAt(t, dir)
	if mustPublicKey(t, s.id) != mustPublicKey(t, newKey) {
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
	unconfirmed, err := os.ReadFile(filepath.Join(dir, unconfirmedFile))
	if err != nil {
		t.Fatal(err)
	}
	// vlt.age now holds an X25519 key that is not the one the upgrade kept.
	other := legacyVaultKey(t)
	defer other.Zero()
	revert(t, dir, other, internalPass, true)

	s := openAt(t, dir)
	if s.id.PostQuantum() {
		t.Fatal("the upgrade was recovered over a key it didn't replace")
	}
	s.Close()
	<-s.Closed()
	if after, _ := os.ReadFile(filepath.Join(dir, unconfirmedFile)); !bytes.Equal(after, unconfirmed) {
		t.Fatalf("%s changed", unconfirmedFile)
	}
}

func TestChangePassphrase_MovesTheUnconfirmedKeyToTheNewPassphrase(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	s := openAt(t, dir)
	if err := s.ChangePassphrase(context.Background(), internalPass, "a-new-passphrase"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	<-s.Closed()
	data, err := os.ReadFile(filepath.Join(dir, unconfirmedFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crypto.UnwrapIdentity(internalPass, data); err == nil {
		t.Fatalf("%s still opens with the old passphrase", unconfirmedFile)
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

func TestCopyTo_CarriesTheUnconfirmedKey(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	s := openAt(t, dir)
	dest := filepath.Join(t.TempDir(), "moved")
	if err := s.CopyTo(context.Background(), dest); err != nil {
		t.Fatal(err)
	}
	if !exists(t, filepath.Join(dest, unconfirmedFile)) {
		t.Fatalf("CopyTo left %s behind", unconfirmedFile)
	}
}

func TestExists_AFolderHoldingOnlyAnUnconfirmedKeyIsAVault(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, unconfirmedFile), []byte("x"), 0o600); err != nil {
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
			_ = f.WriteFileAtomic(keyFile, theirs)
		}}
	}))
	if got := fileBytes(t, filepath.Join(dir, keyFile)); !bytes.Equal(got, theirs) {
		t.Fatal("the upgrade was put back over the older copy's vlt.age")
	}
	if s.id.PostQuantum() {
		t.Error("the Store holds the new key, which vlt.age doesn't")
	}
	assertReadable(t, s, "a", "b", "c")
}

func TestUpgrade_AbandonsItsCommitIfTheUnconfirmedKeyIsReplacedJustBefore(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	before := fileBytes(t, filepath.Join(dir, keyFile))
	theirs := []byte("another upgrade's key")

	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return afterExclusive{vaultFS: f, name: unconfirmedFile, then: func(f vaultFS) {
			_ = f.WriteFileAtomic(unconfirmedFile, theirs)
		}}
	}))
	assertNotUpgraded(t, s, dir, before)
	if got := fileBytes(t, filepath.Join(dir, unconfirmedFile)); !bytes.Equal(got, theirs) {
		t.Errorf("the other upgrade's %s was removed or replaced", unconfirmedFile)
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
	if s.UpgradeUndone() {
		t.Error("an upgrade that could be put back is reported undone")
	}
	s.Close()
	<-s.Closed()
	assertPostQuantum(t, dir, []string{"work/a.age", "work/b.age", "work/c.age", "work/d.age"})
	assertRetiredHolds(t, dir, oldKey)
}

func TestUpgrade_AFailedKeySwapKeepsTheNewKeyForTheNextUnlock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a")
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return keySwapFails{f} }))
	if s.id.PostQuantum() {
		t.Fatal("the upgrade committed although vlt.age couldn't be replaced")
	}
	s.Close()
	<-s.Closed()
	kept, err := crypto.UnwrapIdentity(internalPass, fileBytes(t, filepath.Join(dir, unconfirmedFile)))
	if err != nil {
		t.Fatalf("%s doesn't hold the new key: %v", unconfirmedFile, err)
	}
	defer kept.Zero()

	again := openAt(t, dir)
	if mustPublicKey(t, again.id) != mustPublicKey(t, kept) {
		t.Error("the next unlock didn't finish the upgrade with the key it kept")
	}
	assertReadable(t, again, "a")
	again.Close()
	<-again.Closed()
	assertPostQuantum(t, dir, rels)
}
