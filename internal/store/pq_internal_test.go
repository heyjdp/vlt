package store

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"filippo.io/age"

	"github.com/heyjdp/vlt/internal/crypto"
)

// legacyVaultKey returns an X25519 vault key, as vlt 0.1 to 0.3 made.
func legacyVaultKey(t *testing.T) *crypto.Identity {
	t.Helper()
	x, err := age.GenerateX25519Identity() //nolint:staticcheck // vlt still reads vaults made with X25519 keys, so tests make them
	if err != nil {
		t.Fatal(err)
	}
	id, err := crypto.ParseIdentity([]byte(x.String()))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// writeFormat2 writes a format-2 vault, as vlt 0.1 to 0.3 left it: an X25519
// vault key in vlt.age and secrets in work/ encrypted to it. It returns the
// secrets' file names, relative to dir.
func writeFormat2(t *testing.T, dir string, names ...string) []string {
	t.Helper()
	key := legacyVaultKey(t)
	defer key.Zero()
	wrapped, err := crypto.WrapIdentity(internalPass, key, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, keyFile), wrapped, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, formatFile), []byte(`{"format":2}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return writeSecretsTo(t, dir, key, names...)
}

// writeSecretsTo writes password secrets in work/, encrypted to key.
func writeSecretsTo(t *testing.T, dir string, key *crypto.Identity, names ...string) []string {
	t.Helper()
	s := New(key, dir, quiet())
	rels := make([]string, 0, len(names))
	for _, name := range names {
		if err := s.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: name, Group: "work", Value: "pw-" + name}); err != nil {
			t.Fatal(err)
		}
		rels = append(rels, "work/"+Slugify(name)+".age")
	}
	return rels
}

// stanzas returns the recipient types in an age file's header.
func stanzas(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	header, _, _ := bytes.Cut(data, []byte("\n---"))
	var types []string
	for line := range bytes.SplitSeq(header, []byte("\n")) {
		if f := bytes.Fields(line); len(f) > 1 && string(f[0]) == "->" {
			types = append(types, string(f[1]))
		}
	}
	return types
}

// assertPostQuantum fails unless every secret in rels is encrypted to the
// hybrid post-quantum key only, vlt.json records format 3, vlt.age holds a
// post-quantum key and no migration is left over.
func assertPostQuantum(t *testing.T, dir string, rels []string) {
	t.Helper()
	for _, rel := range rels {
		if got := stanzas(t, filepath.Join(dir, rel)); len(got) != 1 || got[0] != "mlkem768x25519" {
			t.Errorf("%s is encrypted to %v; want only mlkem768x25519", rel, got)
		}
	}
	if m, err := readMarker(localFS{root: dir}); err != nil || m.Format != 3 || m.Rewrite {
		t.Errorf("vlt.json = %+v (%v); want format 3 with nothing left to rewrite", m, err)
	}
	wrapped, err := os.ReadFile(filepath.Join(dir, keyFile))
	if err != nil {
		t.Fatal(err)
	}
	key, err := crypto.UnwrapIdentity(internalPass, wrapped)
	if err != nil {
		t.Fatalf("unwrap vlt.age: %v", err)
	}
	defer key.Zero()
	if !key.PostQuantum() {
		t.Error("vlt.age holds a legacy X25519 key")
	}
	if _, err := os.Stat(filepath.Join(dir, migratingFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s left over: %v", migratingFile, err)
	}
}

// assertReadable fails unless s reads every named secret in work/.
func assertReadable(t *testing.T, s *Store, names ...string) {
	t.Helper()
	for _, name := range names {
		got, err := s.Get(context.Background(), name, "work")
		if err != nil {
			t.Errorf("Get %q: %v", name, err)
			continue
		}
		if got.Value != "pw-"+name {
			t.Errorf("Get %q: value %q", name, got.Value)
		}
	}
}

func TestCreate_MakesAPostQuantumFormat3Vault(t *testing.T) {
	t.Parallel()
	s := openedVault(t)
	dir := s.loc.Path
	if err := s.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "a", Group: "work", Value: "pw-a"}); err != nil {
		t.Fatal(err)
	}
	assertPostQuantum(t, dir, []string{"work/a.age"})
}

func TestOpen_UpgradesAFormat2VaultToAPostQuantumKey(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a", "b", "c")

	var derivations int
	s := openAt(t, dir, withKDFCounter(&derivations))
	if !s.keys.vault.PostQuantum() {
		t.Fatal("the opened vault still uses its legacy key")
	}
	if derivations != 2 {
		t.Errorf("upgrade ran %d scrypt derivations; want 2 (unlock, wrap the new key)", derivations)
	}
	if skipped := s.UpgradeReport().Skipped; len(skipped) != 0 {
		t.Errorf("skipped %v", skipped)
	}
	assertReadable(t, s, "a", "b", "c")
	assertPostQuantum(t, dir, rels)

	s.Close()
	<-s.Closed()
	derivations = 0
	again := openAt(t, dir, withKDFCounter(&derivations))
	assertReadable(t, again, "a", "b", "c")
	if derivations != 1 {
		t.Errorf("unlocking the upgraded vault ran %d scrypt derivations; want 1", derivations)
	}
}

func TestOpen_LeavesAFormat2VaultOpenElsewhereForLater(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a")
	before, err := os.ReadFile(filepath.Join(dir, rels[0]))
	if err != nil {
		t.Fatal(err)
	}
	// Another computer has it open, with the legacy key in memory: its saves
	// would be unreadable once that key is gone.
	plantLockAt(t, dir, &LockInfo{Host: "laptop.local", PID: 4242, Token: "theirs"})

	s := openAt(t, dir)
	if _, elsewhere := s.OpenElsewhere(); !elsewhere {
		t.Fatal("the vault should be reported open elsewhere")
	}
	if s.keys.vault.PostQuantum() {
		t.Fatal("a vault open elsewhere must not be upgraded")
	}
	if after, _ := os.ReadFile(filepath.Join(dir, rels[0])); !bytes.Equal(before, after) {
		t.Fatal("a secret was rewritten")
	}
	if f, _ := readFormat(localFS{root: dir}); f != 2 {
		t.Fatalf("vlt.json records format %d; want 2 still", f)
	}
	if _, err := os.Stat(filepath.Join(dir, migratingFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("no upgrade should have started: %v", err)
	}
	assertReadable(t, s, "a")
	if err := s.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "b", Group: "work", Value: "pw-b"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	<-s.Closed()

	// Once the other copy has closed it, the next unlock upgrades it.
	if err := os.Remove(filepath.Join(dir, lockFile)); err != nil {
		t.Fatal(err)
	}
	upgraded := openAt(t, dir)
	assertReadable(t, upgraded, "a", "b")
	assertPostQuantum(t, dir, append(rels, "work/b.age"))
}

func TestOpen_AnUpgradeStoppedBeforeItsCommitIsMadeAgain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a", "b")
	oldKey := legacyKeyOf(t, dir)

	// An upgrade claimed the vault and kept the old key, then stopped before
	// replacing vlt.age: nothing is encrypted to its key yet.
	abandoned, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	defer abandoned.Zero()
	staged, err := crypto.WrapIdentity(internalPass, abandoned, 10)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := crypto.WrapIdentityToKey(abandoned, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, migratingFile), staged, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, retiredFile), kept, 0o600); err != nil {
		t.Fatal(err)
	}

	s := openAt(t, dir)
	assertReadable(t, s, "a", "b")
	assertPostQuantum(t, dir, rels)
	if mustPublicKey(t, s.keys.vault) == mustPublicKey(t, abandoned) {
		t.Error("the upgrade should start again with a key of its own")
	}
}

func mustPublicKey(t *testing.T, id *crypto.Identity) string {
	t.Helper()
	pub, err := id.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	return pub
}

func TestOpen_AnUpgradeStoppedJustAfterItsCommitIsFinished(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a", "b")
	oldKey := legacyKeyOf(t, dir)

	// vlt.age holds the new key and the old one is kept, but vlt.json still
	// says format 2, the claim is still there and no secret is rewritten.
	newKey, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	defer newKey.Zero()
	wrapped, err := crypto.WrapIdentity(internalPass, newKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := crypto.WrapIdentityToKey(newKey, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{retiredFile: kept, keyFile: wrapped, migratingFile: wrapped} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := openAt(t, dir)
	assertReadable(t, s, "a", "b")
	assertPostQuantum(t, dir, rels)
	if mustPublicKey(t, s.keys.vault) != mustPublicKey(t, newKey) {
		t.Error("the committed key was replaced")
	}
}

func TestOpen_FinishesAFormat1MigrationAnEarlierVltBeganAndUpgradesItAtTheNextUnlock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeLegacy(t, dir, "a", "b", "c")

	// An earlier vlt (0.1 to 0.3) began migrating to an X25519 key and re-encrypted one secret.
	oldKey := legacyVaultKey(t)
	defer oldKey.Zero()
	wrapped, err := crypto.WrapIdentity(internalPass, oldKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, migratingFile), wrapped, 0o600); err != nil {
		t.Fatal(err)
	}
	if done, err := New(oldKey, dir, quiet()).migrateFile(internalPass, "work/a.age"); err != nil || !done {
		t.Fatalf("migrateFile: done=%v err=%v", done, err)
	}

	s := openAt(t, dir)
	if skipped := s.UpgradeReport().Skipped; len(skipped) != 0 {
		t.Errorf("skipped %v", skipped)
	}
	for _, name := range []string{"a", "b", "c"} {
		if _, err := s.Get(context.Background(), name, "work"); err != nil {
			t.Errorf("Get %q: %v", name, err)
		}
	}
	// The older copy may still be finishing the same migration, and would
	// write its key back: the upgrade waits for the next unlock.
	if s.keys.vault.PostQuantum() {
		t.Fatal("the upgrade should wait for the next unlock")
	}
	s.Close()
	<-s.Closed()

	again := openAt(t, dir)
	if !again.keys.vault.PostQuantum() {
		t.Fatal("the next unlock should upgrade")
	}
	assertPostQuantum(t, dir, []string{"work/a.age", "work/b.age", "work/c.age"})
}

func TestOpen_MigratesAFormat1VaultStraightToAPostQuantumKey(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeLegacy(t, dir, "a", "b")

	s := openAt(t, dir)
	if !s.keys.vault.PostQuantum() {
		t.Fatal("a migrated format-1 vault should have a post-quantum key")
	}
	assertPostQuantum(t, dir, []string{"work/a.age", "work/b.age"})
}

// secondWriteFails fails the second write of a secret file, as a full disk
// or a dropped connection would part-way through an upgrade.
type secondWriteFails struct {
	vaultFS
	writes *int
}

func (f secondWriteFails) WriteFileAtomic(name string, data []byte) error {
	if filepath.Ext(name) == ".age" && filepath.Dir(name) == "work" {
		*f.writes++
		if *f.writes == 2 {
			return errors.New("disk full")
		}
	}
	return f.vaultFS.WriteFileAtomic(name, data)
}

func TestOpen_AnUpgradeThatCantRewriteASecretStillUnlocksAndFinishesLater(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a", "b", "c")

	var writes int
	s, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10),
		withFS(func(f vaultFS) vaultFS { return secondWriteFails{vaultFS: f, writes: &writes} }))
	if err != nil {
		t.Fatalf("a secret that can't be rewritten must not lock the vault: %v", err)
	}
	assertReadable(t, s, "a", "b", "c")
	if err := s.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "d", Group: "work", Value: "pw-d"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	<-s.Closed()
	if m, err := readMarker(localFS{root: dir}); err != nil || m.Format != 3 || !m.Rewrite {
		t.Errorf("vlt.json = %+v (%v); want format 3 with secrets left to rewrite", m, err)
	}

	again := openAt(t, dir)
	assertReadable(t, again, "a", "b", "c", "d")
	assertPostQuantum(t, dir, append(rels, "work/d.age"))
}

// legacyKeyOf unwraps the X25519 key from a format-2 vault's vlt.age, as a
// copy of vlt that has the vault open holds it.
func legacyKeyOf(t *testing.T, dir string) *crypto.Identity {
	t.Helper()
	wrapped, err := os.ReadFile(filepath.Join(dir, keyFile))
	if err != nil {
		t.Fatal(err)
	}
	key, err := crypto.UnwrapIdentity(internalPass, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(key.Zero)
	return key
}

func TestOpen_SavesByACopyStillHoldingTheOldKeyStayReadable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	// An older copy of vlt opened the vault while another held its lock, so
	// it wrote no lock of its own, and still holds the X25519 key.
	older := New(legacyKeyOf(t, dir), dir, quiet())

	upgraded := openAt(t, dir)
	if !upgraded.keys.vault.PostQuantum() {
		t.Fatal("the vault was not upgraded")
	}
	if err := older.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "late", Group: "work", Value: "pw-late"}); err != nil {
		t.Fatal(err)
	}
	upgraded.Close()
	<-upgraded.Closed()

	s := openAt(t, dir)
	assertReadable(t, s, "a", "late")
	listed, err := s.Contents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Secrets) != 2 || len(listed.Unreadable) != 0 {
		t.Fatalf("Contents = %d secrets, unreadable %v; want both secrets", len(listed.Secrets), listed.Unreadable)
	}
	// Saving it again moves it to the post-quantum key.
	late, err := s.Get(context.Background(), "late", "work")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(context.Background(), late); err != nil {
		t.Fatal(err)
	}
	if got := stanzas(t, filepath.Join(dir, "work", "late.age")); len(got) != 1 || got[0] != "mlkem768x25519" {
		t.Fatalf("a saved secret is encrypted to %v", got)
	}
}

func TestUpgrade_KeepsTheOldKeyEncryptedToTheNewOneAcrossAPassphraseChange(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	older := New(legacyKeyOf(t, dir), dir, quiet())

	s := openAt(t, dir)
	if got := stanzas(t, filepath.Join(dir, retiredFile)); len(got) != 1 || got[0] != "mlkem768x25519" {
		t.Fatalf("%s is encrypted to %v; want only the new key", retiredFile, got)
	}
	if err := older.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "late", Group: "work", Value: "pw-late"}); err != nil {
		t.Fatal(err)
	}
	if err := s.ChangePassphrase(context.Background(), internalPass, "a-new-passphrase"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	<-s.Closed()

	reopened, err := Open(context.Background(), dir, "a-new-passphrase", quiet(), WithWorkFactor(10))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	assertReadable(t, reopened, "a", "late")
}

func TestChangePassphrase_RemovesAClaimHoldingTheKeyUnderTheOldPassphrase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	s := openAt(t, dir)
	// An upgrade that couldn't remove its claim after the commit leaves the
	// vault key wrapped to the passphrase of the time.
	claim, err := crypto.WrapIdentity(internalPass, s.keys.vault, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, migratingFile), claim, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.ChangePassphrase(context.Background(), internalPass, "a-new-passphrase"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, migratingFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the old passphrase still unwraps the vault key from %s: %v", migratingFile, err)
	}
}

func TestUpgrade_NeverReplacesAnUpgradeAnotherCopyFinished(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a", "b")

	// This copy unlocks with the X25519 key; before it takes the lock,
	// another copy upgrades the vault and closes it.
	o := buildOptions([]Option{WithWorkFactor(10)})
	slow, err := open(context.Background(), localFS{root: dir}, Location{Path: dir}, internalPass, quiet(), o)
	if err != nil {
		t.Fatal(err)
	}
	other := openAt(t, dir)
	theirs := mustPublicKey(t, other.keys.vault)
	other.Close()
	<-other.Closed()

	slow.lock(context.Background())
	if err := slow.upgradeKey(context.Background(), internalPass); err != nil {
		t.Fatal(err)
	}
	if slow.keys.vault.PostQuantum() {
		t.Error("this copy made an upgrade of its own")
	}
	slow.Close()
	<-slow.Closed()

	s := openAt(t, dir)
	if mustPublicKey(t, s.keys.vault) != theirs {
		t.Fatal("the other copy's upgrade was replaced")
	}
	assertReadable(t, s, "a", "b")
}

func TestOpen_AnOlderCopysPassphraseChangeBeforeTheCommitIsKept(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a", "b")
	oldKey := legacyKeyOf(t, dir)

	// An upgrade claimed the vault and stopped; then an older copy changed
	// the passphrase in vlt.age.
	newKey, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	defer newKey.Zero()
	staged, err := crypto.WrapIdentity(internalPass, newKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, migratingFile), staged, 0o600); err != nil {
		t.Fatal(err)
	}
	rewrapped, err := crypto.WrapIdentity("the-new-passphrase", oldKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, keyFile), rewrapped, 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := Open(context.Background(), dir, "the-new-passphrase", quiet(), WithWorkFactor(10))
	if err != nil {
		t.Fatalf("the passphrase vlt.age now takes must open the vault: %v", err)
	}
	defer s.Close()
	assertReadable(t, s, "a", "b")
	if !s.keys.vault.PostQuantum() {
		t.Error("the vault should be upgraded under the new passphrase")
	}
	for _, rel := range rels {
		if got := stanzas(t, filepath.Join(dir, rel)); len(got) != 1 || got[0] != "mlkem768x25519" {
			t.Errorf("%s is encrypted to %v", rel, got)
		}
	}
	for _, pass := range []string{internalPass, "not-either"} {
		if _, err := Open(context.Background(), dir, pass, quiet(), WithWorkFactor(10)); !errors.Is(err, ErrWrongPassphrase) {
			t.Errorf("Open(%q) = %v; want ErrWrongPassphrase", pass, err)
		}
	}
}

func TestCopyTo_CarriesTheOldKeyWithAnUpgradedVault(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	older := New(legacyKeyOf(t, dir), dir, quiet())
	s := openAt(t, dir)
	if err := older.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "late", Group: "work", Value: "pw-late"}); err != nil {
		t.Fatal(err)
	}

	dest := filepath.Join(t.TempDir(), "moved")
	if err := s.CopyTo(context.Background(), dest); err != nil {
		t.Fatalf("CopyTo: %v", err)
	}
	assertReadable(t, openAt(t, dest), "a", "late")
}

func TestOpen_AFormat2VaultWithoutItsKeyIsStillKeyMissing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	if err := os.Remove(filepath.Join(dir, keyFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10)); !errors.Is(err, ErrKeyMissing) {
		t.Fatalf("err = %v; want ErrKeyMissing", err)
	}
}

func TestCopyTo_MovesAVaultWithSecretsLeftToRewrite(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a", "b", "c")

	var writes int
	s, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10),
		withFS(func(f vaultFS) vaultFS { return secondWriteFails{vaultFS: f, writes: &writes} }))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dest := filepath.Join(t.TempDir(), "moved")
	if err := s.CopyTo(context.Background(), dest); err != nil {
		t.Fatalf("CopyTo: %v", err)
	}
	assertReadable(t, openAt(t, dest), "a", "b", "c")
}

func TestGet_SaysWhyAFileOnThePreviousKeyCantBeRead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	older := New(legacyKeyOf(t, dir), dir, quiet())
	upgraded := openAt(t, dir)
	upgraded.Close()
	<-upgraded.Closed()
	if err := older.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "late", Group: "work", Value: "pw-late"}); err != nil {
		t.Fatal(err)
	}
	// An older vlt moved the vault without vlt.retired.age.
	if err := os.Remove(filepath.Join(dir, retiredFile)); err != nil {
		t.Fatal(err)
	}

	s := openAt(t, dir)
	assertReadable(t, s, "a")
	if _, err := s.Get(context.Background(), "late", "work"); !errors.Is(err, errNoRetiredKey) {
		t.Fatalf("Get = %v; want errNoRetiredKey", err)
	}
}

func TestOpen_ADamagedRetiredKeyDoesntStopTheUnlock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	s := openAt(t, dir)
	s.Close()
	<-s.Closed()
	if err := os.WriteFile(filepath.Join(dir, retiredFile), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertReadable(t, openAt(t, dir), "a")
}

func TestChangePassphrase_RefusesWhenVltAgeChangedMeanwhile(t *testing.T) {
	t.Parallel()
	dir := closedVault(t)
	theirKey, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	defer theirKey.Zero()
	theirs, err := crypto.WrapIdentity(internalPass, theirKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return &replaceOnce{vaultFS: f, other: theirs, calls: &calls}
	}))
	err = s.ChangePassphrase(context.Background(), internalPass, "a-new-passphrase")
	if err == nil || ChangeOf(err) != Unchanged || !errors.Is(err, errKeyFileChanged) {
		t.Fatalf("ChangePassphrase = %v (%v); want errKeyFileChanged, unchanged", err, ChangeOf(err))
	}
	if !bytes.Equal(theirs, fileBytes(t, filepath.Join(dir, keyFile))) {
		t.Fatal("the other copy's vlt.age was overwritten")
	}
}

// replaceOnce writes other to vlt.age the first time the vault reads it
// after unlocking (the read ChangePassphrase starts with), as another copy
// replacing it during the passphrase change would.
type replaceOnce struct {
	vaultFS
	other []byte
	calls *int
}

func (f *replaceOnce) ReadFile(name string) ([]byte, error) {
	data, err := f.vaultFS.ReadFile(name)
	if name == keyFile {
		*f.calls++
		if *f.calls == 2 { // 1: Open; 2: ChangePassphrase
			_ = f.WriteFileAtomic(keyFile, f.other)
		}
	}
	return data, err
}

func TestOpen_RemovesAStaleClaimEvenWhileTheVaultIsOpenElsewhere(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	// An upgrade that stopped left its claim, which keeps older vlt out.
	abandoned, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	defer abandoned.Zero()
	staged, err := crypto.WrapIdentity(internalPass, abandoned, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, migratingFile), staged, 0o600); err != nil {
		t.Fatal(err)
	}
	plantLockAt(t, dir, &LockInfo{Host: "laptop.local", PID: 4242, Token: "theirs"})

	s := openAt(t, dir)
	if _, elsewhere := s.OpenElsewhere(); !elsewhere {
		t.Fatal("the vault should be open elsewhere")
	}
	if _, err := os.Stat(filepath.Join(dir, migratingFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the stale claim should be removed: %v", err)
	}
}
