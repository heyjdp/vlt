package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/heyjdp/vlt/internal/crypto"
)

// Migration to format 3 (secrets encrypted to a post-quantum vault key) from
// format 1 (every secret encrypted directly to the passphrase, vlt.age =
// Enc("unlocked")) or format 2 (secrets encrypted to an X25519 vault key,
// which a future quantum computer could break; an upgrade).
//
// The steps are ordered so that a crash at any point leaves a vault that the
// next Open can finish migrating, and no secret is ever unreadable:
//
//  1. Generate the new vault key and write it, wrapped, to
//     vlt.migrating.age. The write is exclusive; if the file already exists
//     (another instance got there first), migration resumes with that key
//     instead, or, for an upgrade, this Store stays on the old key.
//  2. Upgrade only: keep the old X25519 key in vlt.retired.age, encrypted to
//     the new key (see keepRetired).
//  3. Re-encrypt each secret to the new key, one atomic write per file.
//     Files that already decrypt with the new key are skipped, so step 3 is
//     idempotent and resumable. The old secrets are read with the old key
//     (format 2), or with the passphrase (format 1).
//  4. Atomically replace vlt.age (the legacy sentinel or X25519 key) with
//     the wrapped new key, then write vlt.json and delete vlt.migrating.age.
//
// Files that decrypt with neither are left untouched and reported via
// Store.SkippedFiles: they were already unreadable, and migration must not
// destroy data it cannot read.
//
// An upgrade keeps the old key for good, because the vault may still get
// files encrypted to it: a copy of vlt that had the vault open before the
// upgrade, without holding its lock, still holds the old key and saves
// secrets with it, and an older vlt can't be told about the upgrade. The
// Store reads such a file with the retired key, and saving it again moves
// it to the new key. So an upgrade that can't rewrite a secret (a file it
// may not write, a server that refuses) doesn't fail Open either: the
// secret stays readable, and the upgrade is left for the next Open to
// finish. A format-1 migration has no old key to keep; one that fails
// fails Open, and the next Open resumes it.
//
// An upgrade starts only while the Store holds the vault's lock (see
// upgradeKey), so that a copy of vlt editing the vault doesn't have an edit
// overwritten by the upgrade's rewrite of the same file. A format-1
// migration that vlt 0.1 to 0.3 began has an X25519 key in
// vlt.migrating.age; it is finished as format 2, then upgraded.

// oldKeys are what a migration reads a secret not yet migrated with.
type oldKeys struct {
	// passphrase reads format-1 secrets, encrypted to it.
	passphrase string
	// vaultKey, if set, is the X25519 key format-2 secrets are encrypted to.
	vaultKey *crypto.Identity
}

// beginMigration starts migrating the format-1 vault in fsys.
func beginMigration(ctx context.Context, fsys vaultFS, loc Location, passphrase string, log *slog.Logger, o options) (*Store, error) {
	id, err := crypto.GenerateIdentity()
	if err != nil {
		return nil, fmt.Errorf("store.migrate: %w", err)
	}
	wrapped, err := o.wrap(passphrase, id)
	if err != nil {
		id.Zero()
		return nil, fmt.Errorf("store.migrate: %w", err)
	}
	// Exclusive create: if another vlt instance started migrating first, use
	// its key rather than replacing it (which would strand its rewrites).
	err = fsys.WriteFileExclusive(migratingFile, wrapped)
	if errors.Is(err, fs.ErrExist) {
		id.Zero()
		existing, readErr := fsys.ReadFile(migratingFile)
		if readErr != nil {
			return nil, fmt.Errorf("store.migrate: %w", readErr)
		}
		return resumeMigration(ctx, fsys, loc, passphrase, existing, log, o)
	}
	if err != nil {
		id.Zero()
		return nil, fmt.Errorf("store.migrate: write %s: %w", migratingFile, err)
	}
	log.Info("migrating vault to format 3", "location", loc.String())

	s := newStore(id, fsys, loc, log, o)
	if err := s.finishMigration(ctx, oldKeys{passphrase: passphrase}, wrapped); err != nil {
		id.Zero()
		return nil, err
	}
	return s, nil
}

// resumeMigration continues a migration interrupted after step 1: an
// upgrade if the key it replaces is kept in vlt.retired.age or still in
// vlt.age (one more scrypt), and otherwise a format-1 migration.
func resumeMigration(ctx context.Context, fsys vaultFS, loc Location, passphrase string, wrapped []byte, log *slog.Logger, o options) (*Store, error) {
	o.kdf()
	id, err := crypto.UnwrapIdentity(passphrase, wrapped)
	if err != nil {
		return nil, fmt.Errorf("store.Open: %w", err)
	}
	log.Info("resuming vault migration", "location", loc.String(), "format", formatOf(id))
	s := newStore(id, fsys, loc, log, o)

	if id.PostQuantum() {
		old, kept, err := s.retiredKey(passphrase)
		if err != nil {
			id.Zero()
			return nil, fmt.Errorf("store.Open: %w", err)
		}
		if old != nil {
			s.retired = old
			if !kept {
				return s, nil // logged; the next Open tries again
			}
			if err := s.finishUpgrade(ctx, passphrase, wrapped); err != nil {
				s.ZeroKey()
				return nil, err
			}
			return s, nil
		}
	}
	// A format-1 migration; with an X25519 key, one an earlier vlt began,
	// which Open then upgrades.
	if err := s.finishMigration(ctx, oldKeys{passphrase: passphrase}, wrapped); err != nil {
		id.Zero()
		return nil, err
	}
	return s, nil
}

// retiredKey returns the X25519 key that the upgrade to s.id replaces, and
// whether it is kept in vlt.retired.age: read from there, or, if the
// upgrade stopped before step 2, from vlt.age, and then kept. It returns
// nil for a format-1 migration, which replaces no key.
func (s *Store) retiredKey(passphrase string) (*crypto.Identity, bool, error) {
	data, err := s.fs.ReadFile(retiredFile)
	switch {
	case err == nil:
		old, err := crypto.UnwrapIdentityWithKey(s.id, data)
		if err != nil {
			return nil, false, fmt.Errorf("read %s: %w", retiredFile, err)
		}
		return old, true, nil
	case !errors.Is(err, fs.ErrNotExist):
		return nil, false, err
	}
	old, err := replacedKey(s.fs, passphrase, s.id, s.opts)
	if err != nil || old == nil {
		return nil, false, err
	}
	if err := s.keepRetired(old); err != nil {
		s.log.Warn("vault upgrade unfinished: cannot keep the old key", "location", s.loc.String(), "err", err)
		return old, false, nil
	}
	return old, true, nil
}

// keepRetired writes the old key to vlt.retired.age, encrypted to the new
// vault key, s.id. It is written before any secret is encrypted to the new
// key, and never removed, so that whoever holds the vault key can read every
// file encrypted to either. Encrypted to the post-quantum key, and needing no
// scrypt, it costs a passphrase change nothing.
func (s *Store) keepRetired(old *crypto.Identity) error {
	data, err := crypto.WrapIdentityToKey(s.id, old)
	if err != nil {
		return err
	}
	return s.fs.WriteFileAtomic(retiredFile, data)
}

// replacedKey returns the X25519 vault key that vlt.age holds while an
// upgrade to newKey is under way, or nil if it holds none: vlt.age is
// missing or holds the legacy sentinel (a format-1 migration), or holds
// newKey already (the migration stopped after replacing vlt.age). A
// different post-quantum key is an error: replacing it would lose its
// secrets.
func replacedKey(fsys vaultFS, passphrase string, newKey *crypto.Identity, o options) (*crypto.Identity, error) {
	data, err := fsys.ReadFile(keyFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	plaintext, err := o.decryptWithPassphrase(passphrase, data)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", keyFile, err)
	}
	if !crypto.IsSecretKey(plaintext) {
		crypto.Wipe(plaintext)
		return nil, nil
	}
	key, err := crypto.ParseIdentity(plaintext)
	if err != nil {
		return nil, err
	}
	if !key.PostQuantum() {
		return key, nil
	}
	same, err := sameKey(key, newKey)
	key.Zero()
	if err != nil {
		return nil, err
	}
	if !same {
		return nil, fmt.Errorf("%s and %s hold different vault keys", keyFile, migratingFile)
	}
	return nil, nil
}

// upgradeKey moves a format-2 vault, opened with its X25519 key, to a new
// post-quantum key (format 3), and leaves a post-quantum vault alone. Open
// calls it once it has taken the vault's lock, and it starts only if Open
// did; a vault open elsewhere, or whose lock could not be taken, is left as
// it is until a later unlock. An upgrade that can't start, or can't finish,
// is logged: the Store goes on with whichever key it has, reading files
// encrypted to either, and a later Open finishes the upgrade. Only a
// cancelled ctx is an error.
func (s *Store) upgradeKey(ctx context.Context, passphrase string) error {
	if s.id.PostQuantum() {
		return nil
	}
	if !s.holdsLock() {
		s.log.Info("vault key upgrade postponed: the vault is open elsewhere, or its lock could not be taken",
			"location", s.loc.String())
		return nil
	}
	newKey, err := crypto.GenerateIdentity()
	if err != nil {
		s.log.Warn("vault key upgrade postponed", "location", s.loc.String(), "err", err)
		return nil
	}
	wrapped, err := s.opts.wrap(passphrase, newKey)
	if err == nil {
		err = s.fs.WriteFileExclusive(migratingFile, wrapped)
	}
	if err != nil {
		// fs.ErrExist: another copy began an upgrade since open looked, and
		// this Store stays on the old key; the next unlock finishes it.
		newKey.Zero()
		s.log.Warn("vault key upgrade postponed", "location", s.loc.String(), "err", err)
		return nil
	}
	s.log.Info("upgrading vault to a post-quantum key", "location", s.loc.String())

	// The Store has not been returned yet, so nothing else reads s.id.
	old := s.id
	s.id, s.retired = newKey, old
	if err := s.keepRetired(old); err != nil {
		s.log.Warn("vault upgrade unfinished: cannot keep the old key", "location", s.loc.String(), "err", err)
		return nil
	}
	return s.finishUpgrade(ctx, passphrase, wrapped)
}

// holdsLock reports whether this Store holds the vault's lock.
func (s *Store) holdsLock() bool {
	s.lockMu.Lock()
	defer s.lockMu.Unlock()
	return s.lockToken != "" && s.elsewhere == nil
}

// finishMigration runs steps 3–4 of a format-1 migration. Any failure
// fails it, before vlt.age is replaced.
func (s *Store) finishMigration(ctx context.Context, from oldKeys, wrapped []byte) error {
	paths, err := secretFiles(s.fs)
	if err != nil {
		return fmt.Errorf("store.migrate: %w", err)
	}

	migrated := 0
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("store.migrate: %w", err)
		}
		done, err := s.migrateFile(from, path)
		if err != nil {
			return fmt.Errorf("store.migrate %q: %w", path, err)
		}
		if done {
			migrated++
		}
	}
	if err := s.completeMigration(wrapped); err != nil {
		return fmt.Errorf("store.migrate: %w", err)
	}
	s.log.Info("vault migrated", "location", s.loc.String(), "format", formatOf(s.id), "migrated", migrated, "skipped", len(s.skipped))
	return nil
}

// finishUpgrade runs steps 3–4 of an upgrade, with the old key in
// s.retired. A secret that can't be rewritten stays encrypted to the old
// key, which still reads it, and leaves the upgrade for the next Open to
// finish; only a cancelled ctx is an error.
func (s *Store) finishUpgrade(ctx context.Context, passphrase string, wrapped []byte) error {
	paths, err := secretFiles(s.fs)
	if err != nil {
		s.log.Warn("vault upgrade unfinished", "location", s.loc.String(), "err", err)
		return nil
	}
	from := oldKeys{passphrase: passphrase, vaultKey: s.retired}
	migrated, failed := 0, 0
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("store.upgrade: %w", err)
		}
		done, err := s.migrateFile(from, path)
		switch {
		case err != nil:
			s.log.Warn("cannot upgrade secret; it stays readable with the old key", "path", path, "err", err)
			failed++
		case done:
			migrated++
		}
	}
	if failed > 0 {
		s.log.Warn("vault upgrade unfinished", "location", s.loc.String(), "upgraded", migrated, "failed", failed)
		return nil
	}
	if err := s.completeMigration(wrapped); err != nil {
		s.log.Warn("vault upgrade unfinished", "location", s.loc.String(), "err", err)
		return nil
	}
	s.log.Info("vault upgraded", "location", s.loc.String(), "upgraded", migrated, "skipped", len(s.skipped))
	return nil
}

// completeMigration runs step 4: vlt.age, vlt.json, then removing
// vlt.migrating.age. If that is already gone, another copy of vlt finished
// the migration, and the passphrase may have been changed since; vlt.age is
// then left alone.
func (s *Store) completeMigration(wrapped []byte) error {
	if _, err := s.fs.Stat(migratingFile); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := s.fs.WriteFileAtomic(keyFile, wrapped); err != nil {
		return fmt.Errorf("replace %s: %w", keyFile, err)
	}
	if err := s.writeFormatMarker(); err != nil {
		return err
	}
	if err := s.fs.Remove(migratingFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", migratingFile, err)
	}
	return s.fs.SyncDir(".")
}

// migrateFile re-encrypts one secret to the new vault key, s.id. It reports
// whether the file was rewritten. Already-migrated files are left alone, and
// files that from cannot decrypt are recorded in s.skipped.
func (s *Store) migrateFile(from oldKeys, name string) (bool, error) {
	data, err := s.fs.ReadFile(name)
	if err != nil {
		return false, err
	}
	if probe, err := crypto.Decrypt(s.id, data); err == nil {
		crypto.Wipe(probe) // already migrated; the plaintext is not needed
		return false, nil
	}
	if from.vaultKey != nil {
		if plaintext, err := crypto.Decrypt(from.vaultKey, data); err == nil {
			return true, s.reencrypt(name, plaintext)
		}
	}
	if !encryptedToPassphrase(data) {
		// Another vault's file, or damaged: no passphrase reads it.
		s.log.Warn("cannot migrate secret; left untouched", "path", name)
		s.skipped = append(s.skipped, name)
		return false, nil
	}

	plaintext, err := s.opts.decryptWithPassphrase(from.passphrase, data)
	if err == nil && !isSecretEnvelope(plaintext) {
		// Another vault's sentinel or key, e.g. a vault kept in a
		// subfolder: re-encrypting it would lock that vault out.
		crypto.Wipe(plaintext)
		err = errNotASecret
	}
	if err != nil {
		s.log.Warn("cannot migrate secret; left untouched", "path", name, "err", err)
		s.skipped = append(s.skipped, name)
		return false, nil
	}

	return true, s.reencrypt(name, plaintext)
}

// reencrypt writes plaintext, a secret, back to name encrypted to s.id,
// and wipes it.
func (s *Store) reencrypt(name string, plaintext []byte) error {
	ciphertext, err := crypto.Encrypt(s.id, plaintext)
	crypto.Wipe(plaintext)
	if err != nil {
		return err
	}
	return s.fs.WriteFileAtomic(name, ciphertext)
}

// errNotASecret marks a .age file that decrypts but holds no secret.
var errNotASecret = errors.New("file decrypts to something other than a secret (another vault's key?)")

// isSecretEnvelope reports whether plaintext is a secret's JSON envelope.
// A vault's legacy sentinel ("unlocked") and its wrapped key (an age secret
// key) are not, so neither can pass for a secret when a passphrase is
// checked or a format-1 vault is migrated.
func isSecretEnvelope(plaintext []byte) bool {
	trimmed := bytes.TrimSpace(plaintext)
	return len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed)
}
