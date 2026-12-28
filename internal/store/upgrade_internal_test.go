package store

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/heyjdp/vlt/internal/crypto"
)

// More upgrade cases: other storage, races, damaged and partial states.

func TestUpgrade_UpgradesARemoteFormat2Vault(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("pkg/sftp's server needs slash paths")
	}
	loc, dir := remoteLocation(t)
	rels := writeFormat2(t, dir, "a", "b")
	srv := &pipeServer{}
	s, err := Open(context.Background(), loc.String(), internalPass, quiet(), WithWorkFactor(10), withDial(srv.dial))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(); <-s.Closed() })
	assertReadable(t, s, "a", "b")
	assertPostQuantum(t, dir, rels)
}

func TestUpgrade_UpgradeLeavesNestedVaultAndUnreadableFilesAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a")
	// A nested format-2 vault (same passphrase), seen as group "backup".
	nested := filepath.Join(dir, "backup")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFormat2(t, nested, "n")
	if err := os.Rename(filepath.Join(nested, "work", "n.age"), filepath.Join(nested, "n.age")); err != nil {
		t.Fatal(err)
	}
	// Garbage .age file.
	if err := os.WriteFile(filepath.Join(dir, "work", "junk.age"), []byte("not age"), 0o600); err != nil {
		t.Fatal(err)
	}
	nestedKeyBefore := fileBytes(t, filepath.Join(nested, keyFile))
	nestedSecretBefore := fileBytes(t, filepath.Join(nested, "n.age"))
	// Without vlt.json the nested folder looks like a group (as a copy made
	// by hand might), so its files reach migrateFile.
	if err := os.Remove(filepath.Join(nested, formatFile)); err != nil {
		t.Fatal(err)
	}

	var derivations int
	s := openAt(t, dir, withKDFCounter(&derivations))
	assertReadable(t, s, "a")
	assertPostQuantum(t, dir, rels)
	// Unlock and wrapping the new key; the rewrite needs none.
	if derivations != 2 {
		t.Errorf("%d scrypt derivations; want 2", derivations)
	}
	if !bytes.Equal(nestedKeyBefore, fileBytes(t, filepath.Join(nested, keyFile))) {
		t.Error("nested vlt.age rewritten")
	}
	if !bytes.Equal(nestedSecretBefore, fileBytes(t, filepath.Join(nested, "n.age"))) {
		t.Error("nested secret rewritten")
	}
	if junk := fileBytes(t, filepath.Join(dir, "work", "junk.age")); string(junk) != "not age" {
		t.Error("junk rewritten")
	}
}

func TestUpgrade_ChangePassphraseAndCopyToAfterUpgrade(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	s := openAt(t, dir)
	if err := s.ChangePassphrase(context.Background(), internalPass, "new-pass"); err != nil {
		t.Fatalf("ChangePassphrase: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "copy")
	if err := s.CopyTo(context.Background(), dest); err != nil {
		t.Fatalf("CopyTo: %v", err)
	}
	s.Close()
	<-s.Closed()
	for _, d := range []string{dir, dest} {
		o, err := Open(context.Background(), d, "new-pass", quiet(), WithWorkFactor(10))
		if err != nil {
			t.Fatalf("Open %s: %v", d, err)
		}
		assertReadable(t, o, "a")
		if !o.keys.vault.PostQuantum() {
			t.Errorf("%s: not post-quantum", d)
		}
		if f, _ := readFormat(localFS{root: d}); f != 3 {
			t.Errorf("%s: format %d", d, f)
		}
		o.Close()
		<-o.Closed()
	}
}

// cancelAfterFirstWrite cancels ctx after the first secret is rewritten.
type cancelAfterFirstWrite struct {
	vaultFS
	cancel context.CancelFunc
}

func (f cancelAfterFirstWrite) WriteFileAtomic(name string, data []byte) error {
	err := f.vaultFS.WriteFileAtomic(name, data)
	if filepath.Dir(name) == "work" {
		f.cancel()
	}
	return err
}

func TestUpgrade_CancelledUpgradeFailsOpenAndUpgradesNextTime(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a", "b", "c")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := Open(ctx, dir, internalPass, quiet(), WithWorkFactor(10),
		withFS(func(f vaultFS) vaultFS { return cancelAfterFirstWrite{vaultFS: f, cancel: cancel} }))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v; want context.Canceled", err)
	}
	if _, err := os.Stat(filepath.Join(dir, lockFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("lock left behind: %v", err)
	}
	s := openAt(t, dir)
	assertReadable(t, s, "a", "b", "c")
	assertPostQuantum(t, dir, rels)
}

func TestUpgrade_ALeftoverStagedKeyNeverOverridesVltAge(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	s := openAt(t, dir)
	ours := mustPublicKey(t, s.keys.vault)
	s.Close()
	<-s.Closed()
	other, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	defer other.Zero()
	w, err := crypto.WrapIdentity(internalPass, other, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, migratingFile), w, 0o600); err != nil {
		t.Fatal(err)
	}
	before := fileBytes(t, filepath.Join(dir, keyFile))

	again := openAt(t, dir)
	if mustPublicKey(t, again.keys.vault) != ours {
		t.Fatal("the vault opened with the staged key")
	}
	assertReadable(t, again, "a")
	if !bytes.Equal(before, fileBytes(t, filepath.Join(dir, keyFile))) {
		t.Fatal("vlt.age was replaced")
	}
	if _, err := os.Stat(filepath.Join(dir, migratingFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the leftover %s should be removed: %v", migratingFile, err)
	}
}

func TestUpgrade_Format3MarkerWithX25519KeyIsUpgraded(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a")
	if err := os.WriteFile(filepath.Join(dir, formatFile), []byte(`{"format":3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := openAt(t, dir)
	assertReadable(t, s, "a")
	assertPostQuantum(t, dir, rels)
}

func TestUpgrade_Format2MarkerMissingIsRestoredWhenOpenElsewhere(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	if err := os.Remove(filepath.Join(dir, formatFile)); err != nil {
		t.Fatal(err)
	}
	plantLockAt(t, dir, &LockInfo{Host: "laptop.local", PID: 4242, Token: "theirs"})
	s := openAt(t, dir)
	if f, err := readFormat(localFS{root: dir}); err != nil || f != 2 {
		t.Fatalf("format = %d, %v; want 2 restored", f, err)
	}
	if s.keys.vault.PostQuantum() {
		t.Fatal("upgraded while open elsewhere")
	}
}

// A Store opened elsewhere keeps the X25519 key; if another copy upgrades
// meanwhile, what it saves after Open Anyway must stay readable.
func TestUpgrade_StaleLegacyStoreWritesAfterUpgradeElsewhere(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	plantLockAt(t, dir, &LockInfo{Host: "laptop.local", PID: 4242, Token: "theirs"})
	stale := openAt(t, dir) // waiting: open elsewhere, X25519 key in memory
	if err := os.Remove(filepath.Join(dir, lockFile)); err != nil {
		t.Fatal(err)
	}
	up := openAt(t, dir) // takes the lock and upgrades
	up.Close()
	<-up.Closed()
	if err := stale.TakeOver(context.Background()); err != nil { // "Open Anyway"
		t.Fatal(err)
	}
	if err := stale.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "b", Group: "work", Value: "pw-b"}); err != nil {
		t.Fatal(err)
	}
	stale.Close()
	<-stale.Closed()
	fresh := openAt(t, dir)
	if _, err := fresh.Get(context.Background(), "b", "work"); err != nil {
		t.Errorf("a secret saved with the old key is unreadable after the upgrade: %v", err)
	}
}

// keySwapFails fails replacing vlt.age, the last step before the upgrade is
// committed.
type keySwapFails struct{ vaultFS }

func (f keySwapFails) WriteFileAtomic(name string, data []byte) error {
	if name == keyFile {
		return errors.New("disk full")
	}
	return f.vaultFS.WriteFileAtomic(name, data)
}

func TestUpgrade_AFailedKeySwapLeavesTheOldKeyAndUpgradesNextTime(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a", "b")
	failed, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10),
		withFS(func(f vaultFS) vaultFS { return keySwapFails{f} }))
	if err != nil {
		t.Fatalf("a failed key swap must not lock the vault: %v", err)
	}
	assertReadable(t, failed, "a", "b")
	if failed.keys.vault.PostQuantum() {
		t.Error("without the swap, this copy stays on the old key")
	}
	failed.Close()
	<-failed.Closed()
	if _, err := os.Stat(filepath.Join(dir, migratingFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a failed swap should withdraw its claim: %v", err)
	}
	s := openAt(t, dir)
	assertReadable(t, s, "a", "b")
	assertPostQuantum(t, dir, rels)
}

// upgradeRace plants another copy's vlt.migrating.age just before this copy
// claims the upgrade.
type upgradeRace struct {
	vaultFS
	planted []byte
}

func (f upgradeRace) WriteFileExclusive(name string, data []byte) error {
	if name == migratingFile {
		_ = f.vaultFS.WriteFileExclusive(migratingFile, f.planted)
	}
	return f.vaultFS.WriteFileExclusive(name, data)
}

func TestUpgrade_UpgradeNeverOverwritesAnotherCopysNewKey(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	theirs, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	defer theirs.Zero()
	planted, err := crypto.WrapIdentity(internalPass, theirs, 10)
	if err != nil {
		t.Fatal(err)
	}
	mine, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10),
		withFS(func(f vaultFS) vaultFS { return upgradeRace{vaultFS: f, planted: planted} }))
	if err != nil {
		t.Fatalf("another copy's upgrade must not stop this unlock: %v", err)
	}
	if mine.keys.vault.PostQuantum() {
		t.Fatal("this copy should stay on the old key while the other upgrades")
	}
	assertReadable(t, mine, "a")
	mine.Close()
	<-mine.Closed()
	if !bytes.Equal(planted, fileBytes(t, filepath.Join(dir, migratingFile))) {
		t.Fatal("the other copy's claim was overwritten")
	}
	// The claim never became the vault key: a later unlock holding the lock
	// treats it as stale and upgrades with a key of its own.
	s := openAt(t, dir)
	assertReadable(t, s, "a")
	if !s.keys.vault.PostQuantum() || mustPublicKey(t, s.keys.vault) == mustPublicKey(t, theirs) {
		t.Fatal("the next unlock should upgrade with its own key")
	}
}

func TestUpgrade_NoUpgradeWithoutTheLock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return lockWriteFails{vaultFS: f, err: errors.New("read-only")} }))
	if s.keys.vault.PostQuantum() {
		t.Fatal("upgraded a vault whose lock could not be taken")
	}
	if f, _ := readFormat(localFS{root: dir}); f != 2 {
		t.Fatalf("format %d; want 2", f)
	}
}

func TestUpgrade_Format2VaultWithoutKeyButAPassphraseFileIsKeyMissing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	if err := os.Remove(filepath.Join(dir, keyFile)); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	paths := writeLegacy(t, other, "old")
	if err := os.WriteFile(filepath.Join(dir, "work", "old.age"), fileBytes(t, paths[0]), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10)); !errors.Is(err, ErrKeyMissing) {
		t.Fatalf("err = %v; want ErrKeyMissing (a format-2 vault must not be re-migrated as format 1)", err)
	}
}

func TestUpgrade_ResumeWithVltAgeMissing(t *testing.T) {
	t.Parallel()
	// A format-1 vault that lost vlt.age, whose migration (to a PQ key)
	// stopped after step 1.
	dir := t.TempDir()
	writeLegacy(t, dir, "a")
	if err := os.Remove(filepath.Join(dir, keyFile)); err != nil {
		t.Fatal(err)
	}
	k, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	defer k.Zero()
	w, err := crypto.WrapIdentity(internalPass, k, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, migratingFile), w, 0o600); err != nil {
		t.Fatal(err)
	}
	s := openAt(t, dir)
	if _, err := s.Get(context.Background(), "a", "work"); err != nil {
		t.Fatal(err)
	}
	assertPostQuantum(t, dir, []string{"work/a.age"})
}

// commitRace replaces vlt.age just after this copy keeps the old key, as
// another copy committing its own upgrade at that moment would.
type commitRace struct {
	vaultFS
	theirs []byte
}

func (f commitRace) WriteFileAtomic(name string, data []byte) error {
	err := f.vaultFS.WriteFileAtomic(name, data)
	if name == retiredFile {
		_ = f.vaultFS.WriteFileAtomic(keyFile, f.theirs)
	}
	return err
}

func TestUpgrade_AbandonsItsCommitIfVltAgeChangesJustBefore(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	theirKey, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	defer theirKey.Zero()
	theirs, err := crypto.WrapIdentity(internalPass, theirKey, 10)
	if err != nil {
		t.Fatal(err)
	}

	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return commitRace{vaultFS: f, theirs: theirs} }))
	if s.keys.vault.PostQuantum() {
		t.Error("this copy committed over another copy's upgrade")
	}
	if !bytes.Equal(theirs, fileBytes(t, filepath.Join(dir, keyFile))) {
		t.Fatal("the other copy's vlt.age was replaced")
	}
	if _, err := os.Stat(filepath.Join(dir, migratingFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("an abandoned upgrade should withdraw its claim: %v", err)
	}
}
