package store

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/heyjdp/vlt/internal/crypto"
)

// retiredWriteFails fails writing vlt.retired.age, as a full disk or a
// server refusing the write would.
type retiredWriteFails struct{ vaultFS }

func (f retiredWriteFails) WriteFileAtomic(name string, data []byte) error {
	if name == retiredFile {
		return errors.New("disk full")
	}
	return f.vaultFS.WriteFileAtomic(name, data)
}

// keyFileKey unwraps the vault key in dir's vlt.age with internalPass.
func keyFileKey(t *testing.T, dir string) *crypto.Identity {
	t.Helper()
	key, err := crypto.UnwrapIdentity(internalPass, fileBytes(t, filepath.Join(dir, keyFile)))
	if err != nil {
		t.Fatalf("unwrap %s: %v", keyFile, err)
	}
	t.Cleanup(key.Zero)
	return key
}

// assertRetiredHolds fails unless dir's vlt.retired.age, opened with the
// vault key in vlt.age, holds old.
func assertRetiredHolds(t *testing.T, dir string, old *crypto.Identity) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, retiredFile))
	if err != nil {
		t.Fatalf("the old key was not kept: %v", err)
	}
	got, err := crypto.UnwrapIdentityWithKey(keyFileKey(t, dir), data)
	if err != nil {
		t.Fatalf("%s does not open with the vault key: %v", retiredFile, err)
	}
	defer got.Zero()
	if mustPublicKey(t, got) != mustPublicKey(t, old) {
		t.Fatalf("%s holds another key than the one the upgrade replaced", retiredFile)
	}
}

// Kills M30/M31: an upgrade must not replace vlt.age with the new key
// unless the old key was kept first, or files an older copy still saves
// with the old key become unreadable for good.
func TestUpgrade_AnUpgradeThatCantKeepTheOldKeyLeavesVltAgeAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a", "b")
	old := legacyKeyOf(t, dir)

	s, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10),
		withFS(func(f vaultFS) vaultFS { return retiredWriteFails{f} }))
	if err != nil {
		t.Fatalf("an old key that can't be kept must not lock the vault: %v", err)
	}
	if err := New(old, dir, quiet()).Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "late", Group: "work", Value: "pw-late"}); err != nil {
		t.Fatal(err)
	}
	assertReadable(t, s, "a", "b", "late")
	s.Close()
	<-s.Closed()

	if got := mustPublicKey(t, keyFileKey(t, dir)); got != mustPublicKey(t, old) {
		t.Fatal("vlt.age was replaced although the old key was never kept")
	}
	if _, err := os.Stat(filepath.Join(dir, migratingFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("an abandoned upgrade should withdraw its claim: %v", err)
	}

	again := openAt(t, dir)
	assertReadable(t, again, "a", "b", "late")
	assertPostQuantum(t, dir, append(rels, "work/late.age"))
	assertRetiredHolds(t, dir, old)
}

// A damaged vlt.retired.age costs only the files still on the old key.
func TestOpen_ADamagedRetiredKeyLosesOnlyFilesStillOnTheOldKey(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFormat2(t, dir, "a")
	older := New(legacyKeyOf(t, dir), dir, quiet())
	s := openAt(t, dir)
	if err := older.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "late", Group: "work", Value: "pw-late"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	<-s.Closed()
	if err := os.WriteFile(filepath.Join(dir, retiredFile), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}

	log, buf := recordingLog()
	reopened, err := Open(context.Background(), dir, internalPass, log, WithWorkFactor(10))
	if err != nil {
		t.Fatalf("a damaged %s must not lock the vault: %v", retiredFile, err)
	}
	defer reopened.Close()
	assertReadable(t, reopened, "a")
	listed, err := reopened.Contents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(listed.Unreadable, []string{"work/late.age"}) {
		t.Fatalf("Unreadable = %v; want only the file on the old key", listed.Unreadable)
	}
	if !strings.Contains(buf.String(), retiredFile) {
		t.Errorf("the damaged %s was not logged: %q", retiredFile, buf.String())
	}
}

// Contents lists every secret while an upgrade is unfinished: some on the
// new key, some still on the old one.
func TestContents_ListsEverySecretDuringAnUnfinishedUpgrade(t *testing.T) {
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
	if got := stanzas(t, filepath.Join(dir, "work", "b.age")); !slices.Equal(got, []string{"X25519"}) {
		t.Fatalf("the test needs b.age left on the old key; it is on %v", got)
	}
	listed, err := s.Contents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Secrets) != 3 || len(listed.Unreadable) != 0 {
		t.Fatalf("Contents = %d secrets, unreadable %v; want 3 and none", len(listed.Secrets), listed.Unreadable)
	}
}

// An X25519 file from another vault is now read with the retired key: it
// must fail cleanly, stay untouched, cost no scrypt, and not hold up the
// upgrade.
func TestUpgrade_AnotherVaultsX25519FileIsLeftAloneAndListedUnreadable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a")
	other := t.TempDir()
	foreign := writeFormat2(t, other, "x")
	stray := fileBytes(t, filepath.Join(other, foreign[0]))
	if err := os.WriteFile(filepath.Join(dir, "work", "x.age"), stray, 0o600); err != nil {
		t.Fatal(err)
	}

	var derivations int
	s := openAt(t, dir, withKDFCounter(&derivations))
	if derivations != 2 {
		t.Errorf("%d scrypt derivations; want 2", derivations)
	}
	assertPostQuantum(t, dir, rels)
	if !bytes.Equal(stray, fileBytes(t, filepath.Join(dir, "work", "x.age"))) {
		t.Error("another vault's file was rewritten")
	}
	listed, err := s.Contents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(listed.Unreadable, []string{"work/x.age"}) {
		t.Errorf("Unreadable = %v", listed.Unreadable)
	}
}

// An upgrade over SFTP that can't rewrite a file still unlocks, and the
// next unlock finishes it.
func TestUpgrade_ARemoteUpgradeThatCantRewriteAFileFinishesLater(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("pkg/sftp's server needs slash paths")
	}
	loc, dir := remoteLocation(t)
	rels := writeFormat2(t, dir, "a", "b", "c")
	var writes int
	s, err := Open(context.Background(), loc.String(), internalPass, quiet(), WithWorkFactor(10),
		withDial((&pipeServer{}).dial),
		withFS(func(f vaultFS) vaultFS { return secondWriteFails{vaultFS: f, writes: &writes} }))
	if err != nil {
		t.Fatalf("a remote upgrade that can't rewrite a file must not lock the vault: %v", err)
	}
	assertReadable(t, s, "a", "b", "c")
	s.Close()
	<-s.Closed()
	if m, err := readMarker(localFS{root: dir}); err != nil || !m.Rewrite {
		t.Fatalf("vlt.json = %+v (%v); want secrets left to rewrite", m, err)
	}

	again, err := Open(context.Background(), loc.String(), internalPass, quiet(), WithWorkFactor(10), withDial((&pipeServer{}).dial))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close(); <-again.Closed() })
	assertReadable(t, again, "a", "b", "c")
	assertPostQuantum(t, dir, rels)
}

// upgradedWithLateFile returns an upgraded Store on dir, holding a secret
// "late" that a copy still on the old key saved after the upgrade.
func upgradedWithLateFile(t *testing.T, dir string) *Store {
	t.Helper()
	writeFormat2(t, dir, "a")
	older := New(legacyKeyOf(t, dir), dir, quiet())
	s := openAt(t, dir)
	if err := older.Create(context.Background(), &Secret{Version: 1, Type: TypePassword, Name: "late", Group: "work", Value: "pw-late"}); err != nil {
		t.Fatal(err)
	}
	assertReadable(t, s, "late")
	return s
}

// Kills M08/M09: locking the vault must zero the retired key too, or a
// "locked" Store still reads every file on the old key.
func TestZeroKey_AlsoZeroesTheRetiredKey(t *testing.T) {
	t.Parallel()
	for _, lock := range []struct {
		name string
		do   func(*Store)
	}{
		{"ZeroKey", (*Store).ZeroKey},
		{"Close", func(s *Store) { s.Close(); <-s.Closed() }},
	} {
		t.Run(lock.name, func(t *testing.T) {
			t.Parallel()
			s := upgradedWithLateFile(t, t.TempDir())
			lock.do(s)
			if _, err := s.Get(context.Background(), "late", "work"); err == nil {
				t.Fatal("a locked Store still reads a file on the old key")
			}
			if _, err := s.keys.retired.PublicKey(); !errors.Is(err, crypto.ErrIdentityZeroed) {
				t.Fatalf("retired key not zeroed: %v", err)
			}
		})
	}
}

// Kills M11: a stopped copy is resumed only if its vlt.retired.age is this
// vault's; another one must not be overwritten.
func TestCopyTo_RefusesToResumeOverAnotherVaultsRetiredKey(t *testing.T) {
	t.Parallel()
	s := upgradedWithLateFile(t, t.TempDir())
	dest := t.TempDir()
	// A stopped copy of this vault (only its marker so far), next to
	// another vault's old key.
	if err := os.WriteFile(filepath.Join(dest, formatFile), fileBytes(t, filepath.Join(s.loc.Path, formatFile)), 0o600); err != nil {
		t.Fatal(err)
	}
	theirs := []byte("another vault's vlt.retired.age")
	if err := os.WriteFile(filepath.Join(dest, retiredFile), theirs, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.CopyTo(context.Background(), dest); !errors.Is(err, ErrVaultExists) {
		t.Fatalf("CopyTo = %v; want ErrVaultExists", err)
	}
	if !bytes.Equal(theirs, fileBytes(t, filepath.Join(dest, retiredFile))) {
		t.Fatal("another vault's retired key was overwritten")
	}
}

// listingFails fails listing the vault root, as a server refusing a
// directory read would.
type listingFails struct{ vaultFS }

func (f listingFails) ReadDir(string) ([]fs.DirEntry, error) {
	return nil, errors.New("permission denied")
}

// Kills M23: an upgrade that can't even list the secrets still unlocks.
func TestUpgrade_AnUpgradeThatCantListTheSecretsStillUnlocks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rels := writeFormat2(t, dir, "a")
	s, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10),
		withFS(func(f vaultFS) vaultFS { return listingFails{f} }))
	if err != nil {
		t.Fatalf("an upgrade that can't list the vault must not lock it: %v", err)
	}
	assertReadable(t, s, "a")
	s.Close()
	<-s.Closed()
	again := openAt(t, dir)
	assertReadable(t, again, "a")
	assertPostQuantum(t, dir, rels)
}
