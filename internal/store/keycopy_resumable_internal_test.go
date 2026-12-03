package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// copyFiles copies names, vault-relative, from src to dst byte for byte.
func copyFiles(t *testing.T, src, dst string, names ...string) {
	t.Helper()
	for _, name := range names {
		to := filepath.Join(dst, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(to, fileBytes(t, filepath.Join(src, filepath.FromSlash(name))), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A move cut short after copying the secrets and vault-level files of an
// upgraded vault, whose vlt.retired.age or vlt.keycopy.age then changed
// (another upgrade, a passphrase change): every secret there is this
// vault's as it is now, so the folder is this vault's stale copy, not
// another vault. (Mutants: resumable not counting an identical secret as
// ours; vlt.retired.age or vlt.keycopy.age not taken for a vault-level
// file.)
func TestCopyTo_ASecretsCopyWhoseVaultFileChangedSinceIsAStaleCopy(t *testing.T) {
	t.Parallel()
	for _, changed := range []string{retiredFile, keyCopyFile} {
		t.Run(changed, func(t *testing.T) {
			t.Parallel()
			dir, oldKey := upgradedVault(t)
			oldKey.Zero()
			s := openAt(t, dir)
			paths, err := secretFiles(s.fs)
			if err != nil || len(paths) == 0 {
				t.Fatalf("setup: secretFiles = %v, %v", paths, err)
			}
			dest := t.TempDir()
			copyFiles(t, dir, dest, append(paths, formatFile, retiredFile, keyCopyFile)...)
			if err := os.WriteFile(filepath.Join(dest, changed), []byte("an earlier "+changed), 0o600); err != nil {
				t.Fatal(err)
			}

			err = s.CopyTo(context.Background(), dest)
			if !errors.Is(err, ErrStaleCopy) {
				t.Errorf("CopyTo = %v; want ErrStaleCopy (the folder's secrets are this vault's)", err)
			}
		})
	}
}

// A folder with no secrets, whose vlt.json is the same as this vault's
// (every vault of a format has the same one) but whose vlt.retired.age
// differs, holds nothing that is this vault's: it is ErrVaultExists, not
// a stale copy the user is told can be deleted. (Mutant: resumable
// counting an identical vault-level file as ours.)
func TestCopyTo_AnIdenticalMarkerDoesntMakeAFolderThisVaultsCopy(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	oldKey.Zero()
	s := openAt(t, dir)
	dest := t.TempDir()
	copyFiles(t, dir, dest, formatFile)
	if err := os.WriteFile(filepath.Join(dest, retiredFile), []byte("another vault's retired key"), 0o600); err != nil {
		t.Fatal(err)
	}

	err := s.CopyTo(context.Background(), dest)
	if !errors.Is(err, ErrVaultExists) || errors.Is(err, ErrStaleCopy) {
		t.Errorf("CopyTo = %v; want ErrVaultExists, not ErrStaleCopy", err)
	}
}

// errRestorePending, shown when a save or passphrase change is refused,
// says what to do, without claiming an older copy put the previous key
// back: an upgrade stopped before its commit leaves the same state.
func TestErrRestorePending_GivesTheStepsWithoutBlamingAnOlderCopy(t *testing.T) {
	t.Parallel()
	msg := errRestorePending.Error()
	for _, want := range []string{"upgrade", "quit older copies of vlt", "lock the vault, unlock it again"} {
		if !strings.Contains(msg, want) {
			t.Errorf("errRestorePending = %q; want it to say %q", msg, want)
		}
	}
	if strings.Contains(msg, "put the vault's previous key back") {
		t.Errorf("errRestorePending = %q; it blames an older copy, which may not have run", msg)
	}
}
