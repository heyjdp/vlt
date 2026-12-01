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
	x, err := age.GenerateX25519Identity()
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
	if f, err := readFormat(localFS{root: dir}); err != nil || f != 3 {
		t.Errorf("vlt.json records format %d (%v); want 3", f, err)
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
	if !s.id.PostQuantum() {
		t.Fatal("the opened vault still uses its legacy key")
	}
	if derivations != 2 {
		t.Errorf("upgrade ran %d scrypt derivations; want 2 (unlock, wrap the new key)", derivations)
	}
	if skipped := s.SkippedFiles(); len(skipped) != 0 {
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
	if s.id.PostQuantum() {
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

func TestOpen_ResumesAnUpgradeStoppedPartWay(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a", "b", "c")

	// The upgrade wrote vlt.migrating.age and re-encrypted one secret, then
	// stopped.
	wrapped, err := os.ReadFile(filepath.Join(dir, keyFile))
	if err != nil {
		t.Fatal(err)
	}
	oldKey, err := crypto.UnwrapIdentity(internalPass, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	defer oldKey.Zero()
	newKey, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	defer newKey.Zero()
	wrappedNew, err := crypto.WrapIdentity(internalPass, newKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, migratingFile), wrappedNew, 0o600); err != nil {
		t.Fatal(err)
	}
	if done, err := New(newKey, dir, quiet()).migrateFile(oldKeys{vaultKey: oldKey}, rels[0]); err != nil || !done {
		t.Fatalf("migrateFile: done=%v err=%v", done, err)
	}
	first, err := os.ReadFile(filepath.Join(dir, rels[0]))
	if err != nil {
		t.Fatal(err)
	}

	s := openAt(t, dir)
	if skipped := s.SkippedFiles(); len(skipped) != 0 {
		t.Errorf("skipped %v", skipped)
	}
	assertReadable(t, s, "a", "b", "c")
	assertPostQuantum(t, dir, rels)
	if now, _ := os.ReadFile(filepath.Join(dir, rels[0])); !bytes.Equal(first, now) {
		t.Error("a secret already upgraded was rewritten on resume")
	}
	if pub, _ := s.id.PublicKey(); pub != mustPublicKey(t, newKey) {
		t.Error("resume made a new key instead of finishing with the one in vlt.migrating.age")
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

func TestOpen_ResumesAnUpgradeStoppedAfterTheKeySwap(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a")
	s := openAt(t, dir)
	s.Close()
	<-s.Closed()

	// Stopped between replacing vlt.age and writing vlt.json.
	key, err := os.ReadFile(filepath.Join(dir, keyFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, migratingFile), key, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, formatFile), []byte(`{"format":2}`), 0o600); err != nil {
		t.Fatal(err)
	}

	assertReadable(t, openAt(t, dir), "a")
	assertPostQuantum(t, dir, rels)
}

func TestOpen_FinishesAFormat1MigrationAnEarlierVltBeganAndUpgradesIt(t *testing.T) {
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
	if done, err := New(oldKey, dir, quiet()).migrateFile(oldKeys{passphrase: internalPass}, "work/a.age"); err != nil || !done {
		t.Fatalf("migrateFile: done=%v err=%v", done, err)
	}

	s := openAt(t, dir)
	if skipped := s.SkippedFiles(); len(skipped) != 0 {
		t.Errorf("skipped %v", skipped)
	}
	for _, name := range []string{"a", "b", "c"} {
		if _, err := s.Get(context.Background(), name, "work"); err != nil {
			t.Errorf("Get %q: %v", name, err)
		}
	}
	assertPostQuantum(t, dir, []string{"work/a.age", "work/b.age", "work/c.age"})
}

func TestOpen_MigratesAFormat1VaultStraightToAPostQuantumKey(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeLegacy(t, dir, "a", "b")

	s := openAt(t, dir)
	if !s.id.PostQuantum() {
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

func TestOpen_AnUpgradeThatFailsFailsTheUnlockAndResumesNextTime(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a", "b", "c")

	var writes int
	_, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10),
		withFS(func(f vaultFS) vaultFS { return secondWriteFails{vaultFS: f, writes: &writes} }))
	if err == nil {
		t.Fatal("an upgrade that stopped part-way must fail the unlock: half the secrets need the new key")
	}
	if _, err := os.Stat(filepath.Join(dir, lockFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the failed unlock left its lock behind: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, migratingFile)); err != nil {
		t.Errorf("the stopped upgrade should leave %s to resume from: %v", migratingFile, err)
	}

	s := openAt(t, dir)
	assertReadable(t, s, "a", "b", "c")
	assertPostQuantum(t, dir, rels)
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
