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
//     instead.
//  2. Re-encrypt each secret to the new key, one atomic write per file.
//     Files that already decrypt with the new key are skipped, so step 2 is
//     idempotent and resumable. The old secrets are read with the X25519
//     key that vlt.age still holds (format 2), or with the passphrase
//     (format 1).
//  3. Atomically replace vlt.age (the legacy sentinel or X25519 key) with
//     the wrapped new key.
//  4. Write vlt.json, then delete vlt.migrating.age.
//
// Files that decrypt with neither are left untouched and reported via
// Store.SkippedFiles: they were already unreadable, and migration must not
// destroy data it cannot read.
//
// An upgrade from format 2 runs only while the Store holds the vault's lock
// (see upgradeKey). A format-1 migration that vlt 0.2 or 0.3 began has an
// X25519 key in vlt.migrating.age; it is finished as format 2, then
// upgraded.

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

// resumeMigration continues a migration interrupted after step 1. A
// post-quantum key in vlt.migrating.age may be replacing an X25519 key, which
// vlt.age still holds until step 3, so vlt.age is read too: one more scrypt.
func resumeMigration(ctx context.Context, fsys vaultFS, loc Location, passphrase string, wrapped []byte, log *slog.Logger, o options) (*Store, error) {
	o.kdf()
	id, err := crypto.UnwrapIdentity(passphrase, wrapped)
	if err != nil {
		return nil, fmt.Errorf("store.Open: %w", err)
	}
	from := oldKeys{passphrase: passphrase}
	if id.PostQuantum() {
		from.vaultKey, err = replacedKey(fsys, passphrase, id, o)
		if err != nil {
			id.Zero()
			return nil, fmt.Errorf("store.Open: %w", err)
		}
		if from.vaultKey != nil {
			defer from.vaultKey.Zero()
		}
	}
	log.Info("resuming vault migration", "location", loc.String(), "format", formatOf(id))

	s := newStore(id, fsys, loc, log, o)
	if err := s.finishMigration(ctx, from, wrapped); err != nil {
		id.Zero()
		return nil, err
	}
	return s, nil
}

// replacedKey returns the X25519 vault key that vlt.age holds while an
// upgrade to newKey is under way, or nil if it holds none: vlt.age is
// missing or holds the legacy sentinel (a format-1 migration), or holds
// newKey already (the upgrade stopped after step 3). A different
// post-quantum key is an error: replacing it would lose its secrets.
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
// calls it once it has taken the vault's lock, and it runs only if Open
// did: another copy of vlt with the vault open holds the X25519 key, and
// would go on saving secrets encrypted to it that nothing could read once
// the upgrade had replaced it. A vault open elsewhere, or whose lock could
// not be taken, is left as it is until a later unlock. An upgrade that
// fails part-way returns an error, and the next Open resumes it.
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
		return fmt.Errorf("store.upgrade: %w", err)
	}
	wrapped, err := s.opts.wrap(passphrase, newKey)
	if err != nil {
		newKey.Zero()
		return fmt.Errorf("store.upgrade: %w", err)
	}
	if err := s.fs.WriteFileExclusive(migratingFile, wrapped); err != nil {
		// fs.ErrExist: another copy began an upgrade since open looked;
		// the next unlock resumes it.
		newKey.Zero()
		return fmt.Errorf("store.upgrade: write %s: %w", migratingFile, err)
	}
	s.log.Info("upgrading vault to a post-quantum key", "location", s.loc.String())

	// The Store has not been returned yet, so nothing else reads s.id.
	old := s.id
	s.id = newKey
	defer old.Zero()
	return s.finishMigration(ctx, oldKeys{passphrase: passphrase, vaultKey: old}, wrapped)
}

// holdsLock reports whether this Store holds the vault's lock.
func (s *Store) holdsLock() bool {
	s.lockMu.Lock()
	defer s.lockMu.Unlock()
	return s.lockToken != "" && s.elsewhere == nil
}

// finishMigration runs steps 2–4.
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

	if err := s.fs.WriteFileAtomic(keyFile, wrapped); err != nil {
		return fmt.Errorf("store.migrate: replace %s: %w", keyFile, err)
	}
	if err := s.writeFormatMarker(); err != nil {
		return fmt.Errorf("store.migrate: %w", err)
	}
	if err := s.fs.Remove(migratingFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("store.migrate: remove %s: %w", migratingFile, err)
	}
	if err := s.fs.SyncDir("."); err != nil {
		return fmt.Errorf("store.migrate: %w", err)
	}

	s.log.Info("vault migrated", "location", s.loc.String(), "format", formatOf(s.id), "migrated", migrated, "skipped", len(s.skipped))
	return nil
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
