package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/heyjdp/vlt/internal/crypto"
)

// An older vlt (0.1 to 0.3) migrating a format-1 vault holds no lock until
// its migration ends, then replaces vlt.age with its X25519 key. If this
// version resumes that migration and upgrades meanwhile, the older copy's
// last step must not lose the secrets.
func TestOpen_AnOlderCopyFinishingAFormat1MigrationAfterTheUpgradeLosesNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeLegacy(t, dir, "a", "b")

	// The older copy has begun: an X25519 key staged, one secret migrated.
	oldKey := legacyVaultKey(t)
	defer oldKey.Zero()
	theirs, err := crypto.WrapIdentity(internalPass, oldKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, migratingFile), theirs, 0o600); err != nil {
		t.Fatal(err)
	}
	if done, err := New(oldKey, dir, quiet()).migrateFile(internalPass, "work/a.age"); err != nil || !done {
		t.Fatalf("migrateFile: done=%v err=%v", done, err)
	}

	// This version opens it meanwhile: resumes, finishes, takes the lock,
	// upgrades and rewrites.
	s := openAt(t, dir)
	s.Close()
	<-s.Closed()

	// The older copy's step 3 and 4 (its loop found nothing it could read).
	if err := os.WriteFile(filepath.Join(dir, keyFile), theirs, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, formatFile), []byte(`{"format":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(dir, migratingFile))

	again := openAt(t, dir)
	for _, name := range []string{"a", "b"} {
		if _, err := again.Get(context.Background(), name, "work"); err != nil {
			t.Errorf("Get %q: %v", name, err)
		}
	}
}
