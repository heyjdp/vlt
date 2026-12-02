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

// Migration to format 3 (secrets encrypted to a post-quantum vault key).
//
// From format 1 (every secret encrypted directly to the passphrase, vlt.age
// = Enc("unlocked")), the steps are ordered so that a crash at any point
// leaves a vault that the next Open can finish migrating, and no secret is
// ever unreadable:
//
//  1. Generate the vault key and write it, wrapped, to vlt.migrating.age.
//     The write is exclusive; if the file already exists (another instance
//     got there first), migration resumes with that key instead.
//  2. Re-encrypt each secret to the vault key, one atomic write per file.
//     Files that already decrypt with the vault key are skipped, so step 2
//     is idempotent and resumable.
//  3. Atomically replace vlt.age (the legacy sentinel) with the wrapped key.
//  4. Write vlt.json, then delete vlt.migrating.age.
//
// Files that do not decrypt with the passphrase are left untouched and
// reported via Store.SkippedFiles: they were already unreadable, and
// migration must not destroy data it cannot read. A format-1 migration that
// fails fails Open. One that vlt 0.1 to 0.3 began has an X25519 key in
// vlt.migrating.age; it is finished as format 2, then upgraded.
//
// From format 2 (secrets encrypted to an X25519 vault key, which a future
// quantum computer could break), the upgrade (upgradeKey) commits the new
// key in one step, replacing vlt.age, and only then re-encrypts secrets:
//
//  1. Claim the upgrade: write the new key, wrapped, to vlt.migrating.age,
//     exclusively. If another copy of vlt has claimed it, this Store stays
//     on the old key.
//  2. Check that vlt.age is still the file this Store was unlocked with, so
//     that an upgrade another copy finished meanwhile is never replaced.
//  3. Keep the old key in vlt.retired.age, encrypted to the new key.
//  4. Check the claim, vlt.age and vlt.retired.age are still as written,
//     then replace vlt.age with the new key. This is the commit: before it
//     the vault is format 2, after it format 3.
//  5. Write vlt.json (format 3, with secrets still to rewrite) and delete
//     the claim.
//  6. Re-encrypt each secret still encrypted to the old key; then clear the
//     rewrite flag in vlt.json.
//
// The old key is kept for good, because the vault may still get files
// encrypted to it: a copy of vlt that had the vault open before the upgrade
// still holds the old key and saves secrets with it, and an older vlt can't
// be told about the upgrade. The Store reads such a file with the retired
// key, and saving it again moves it to the new key. So step 6 only tidies:
// a secret it can't rewrite stays readable, and the next Open that holds
// the lock tries again. No secret is encrypted to the new key before the
// commit, so an upgrade stopped before it leaves a format-2 vault (and a
// stale claim), and one that fails at any step leaves every secret
// readable.
//
// Three guards cover older copies of vlt (0.1 to 0.3), which know nothing
// of upgrades:
//
//   - An upgrade never runs in the Open that resumed or finished a format-1
//     migration: an older copy may be finishing the same migration,
//     unlocked, and would write its X25519 key into vlt.age after the
//     commit. It waits for the next unlock.
//   - ChangePassphrase re-reads vlt.age just before replacing it, and
//     refuses, unchanged, if another copy changed it meanwhile
//     (errKeyFileChanged), so it never brings back a key the vault no
//     longer uses or undoes another copy's change.
//   - Every Open that reads a key from vlt.age removes a stale claim, with
//     or without the lock (removeStaleClaim), since older vlt can't open a
//     vault that has one. If it is another copy's live claim, that copy's
//     check before its commit stops it.
//
// An older copy already in the middle of writing vlt.age (finishing a
// format-1 migration that spans two of this version's unlocks, or changing
// the passphrase without holding the lock, in the few seconds of the
// commit) can still write its key back after the commit; secrets already
// rewritten to the new key are then unreadable. Older copies should be quit
// before a vault is upgraded.
//
// An upgrade, and the rewrite of step 6, runs only while the Store holds the
// vault's lock, so that a copy of vlt editing the vault doesn't have an edit
// overwritten by the rewrite of the same file, and two copies don't upgrade
// at once; the checks of steps 2 and 4 cover a lock that misleads (two
// computers with the same name).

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
	s.migrated = true
	if err := s.finishMigration(ctx, passphrase, wrapped); err != nil {
		id.Zero()
		return nil, err
	}
	return s, nil
}

// resumeMigration continues a format-1 migration interrupted after step 1.
func resumeMigration(ctx context.Context, fsys vaultFS, loc Location, passphrase string, wrapped []byte, log *slog.Logger, o options) (*Store, error) {
	o.kdf()
	id, err := crypto.UnwrapIdentity(passphrase, wrapped)
	if err != nil {
		return nil, fmt.Errorf("store.Open: %w", err)
	}
	log.Info("resuming vault migration", "location", loc.String(), "format", formatOf(id))

	s := newStore(id, fsys, loc, log, o)
	s.migrated = true
	if err := s.finishMigration(ctx, passphrase, wrapped); err != nil {
		id.Zero()
		return nil, err
	}
	return s, nil
}

// finishMigration runs steps 2–4 of a format-1 migration.
func (s *Store) finishMigration(ctx context.Context, passphrase string, wrapped []byte) error {
	paths, err := secretFiles(s.fs)
	if err != nil {
		return fmt.Errorf("store.migrate: %w", err)
	}

	migrated := 0
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("store.migrate: %w", err)
		}
		done, err := s.migrateFile(passphrase, path)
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
	s.wrappedKey = wrapped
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

// upgradeKey moves a format-2 vault, opened with its X25519 key, to a new
// post-quantum key (format 3), and for a post-quantum vault finishes
// rewriting secrets still encrypted to its old key. Open calls it once it
// has taken the vault's lock, and it does nothing unless Open did: a vault
// open elsewhere, or whose lock could not be taken, is left as it is until
// a later unlock. An upgrade that can't be made is logged, and the Store
// goes on with the key it has; only a cancelled ctx is an error.
func (s *Store) upgradeKey(ctx context.Context, passphrase string) error {
	// With a key in vlt.age, a claim left here is stale: from an upgrade
	// that stopped, or a format-1 migration that this Store finished. Older
	// vlt can't open a vault with one, so it goes whether or not this Store
	// holds the lock; a copy upgrading meanwhile notices before its commit.
	s.removeStaleClaim()
	if !s.holdsLock() {
		if !s.id.PostQuantum() {
			s.log.Info("vault key upgrade postponed: the vault is open elsewhere, or its lock could not be taken",
				"location", s.loc.String())
		}
		return nil
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("store.upgrade: %w", err)
	}
	if !s.id.PostQuantum() && s.migrated {
		// An older copy of vlt may be finishing the same format-1 migration,
		// and would put this key back in vlt.age after the commit.
		s.log.Info("vault key upgrade postponed to the next unlock, after a format-1 migration", "location", s.loc.String())
		return nil
	}
	if !s.id.PostQuantum() && !s.commitNewKey(passphrase) {
		return nil
	}
	if s.rewritePending && s.retired != nil {
		return s.rewriteRetired(ctx)
	}
	return nil
}

// holdsLock reports whether this Store holds the vault's lock.
func (s *Store) holdsLock() bool {
	s.lockMu.Lock()
	defer s.lockMu.Unlock()
	return s.lockToken != "" && s.elsewhere == nil
}

// removeStaleClaim deletes a vlt.migrating.age left with a key already in
// vlt.age: an upgrade that stopped before or after its commit, or a format-1
// migration that stopped after replacing vlt.age. If it is another copy's
// live claim, that copy's own check before its commit stops it.
func (s *Store) removeStaleClaim() {
	if err := s.fs.Remove(migratingFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.log.Warn("cannot remove a stale "+migratingFile, "err", err)
	}
}

// commitNewKey runs steps 1–5 of an upgrade, and reports whether the vault
// now has the new key; this Store then holds it, with the old one as
// s.retired.
func (s *Store) commitNewKey(passphrase string) bool {
	newKey, err := crypto.GenerateIdentity()
	if err != nil {
		s.log.Warn("vault key upgrade postponed", "location", s.loc.String(), "err", err)
		return false
	}
	wrapped, err := s.opts.wrap(passphrase, newKey)
	if err == nil {
		err = s.fs.WriteFileExclusive(migratingFile, wrapped)
	}
	if err != nil {
		// fs.ErrExist: another copy claimed the upgrade first.
		newKey.Zero()
		s.log.Warn("vault key upgrade postponed", "location", s.loc.String(), "err", err)
		return false
	}
	abandon := func(why string, err error) bool {
		newKey.Zero()
		if s.unchanged(migratingFile, wrapped) {
			s.removeStaleClaim()
		}
		s.log.Warn("vault key upgrade abandoned: "+why, "location", s.loc.String(), "err", err)
		return false
	}
	if !s.unchanged(keyFile, s.wrappedKey) {
		return abandon("vlt.age changed since unlock", nil)
	}
	retired, err := crypto.WrapIdentityToKey(newKey, s.id)
	if err == nil {
		err = s.fs.WriteFileAtomic(retiredFile, retired)
	}
	if err != nil {
		return abandon("cannot keep the old key", err)
	}
	if !s.unchanged(migratingFile, wrapped) || !s.unchanged(keyFile, s.wrappedKey) || !s.unchanged(retiredFile, retired) {
		return abandon("the vault changed during the upgrade", nil)
	}
	if err := s.fs.WriteFileAtomic(keyFile, wrapped); err != nil {
		// If it was replaced after all (a lost reply), this Store's saves
		// with the old key are still read with the kept one.
		return abandon("cannot replace vlt.age", err)
	}

	// The Store has not been returned yet, so nothing else reads s.id.
	s.id, s.retired, s.wrappedKey, s.rewritePending = newKey, s.id, wrapped, true
	s.log.Info("vault upgraded to a post-quantum key", "location", s.loc.String())
	if err := s.writeFormatMarker(); err != nil {
		s.log.Warn("cannot record the vault's format", "err", err)
	}
	s.removeStaleClaim()
	if err := s.fs.SyncDir("."); err != nil {
		s.log.Warn("cannot sync the vault folder", "err", err)
	}
	return true
}

// unchanged reports whether the vault-level file name holds exactly data.
func (s *Store) unchanged(name string, data []byte) bool {
	got, err := s.fs.ReadFile(name)
	return err == nil && bytes.Equal(got, data)
}

// rewriteRetired runs step 6 of an upgrade: it re-encrypts every secret
// still encrypted to the retired key to the vault key, and, if none fails,
// clears the rewrite flag in vlt.json. A file that fails is logged and stays
// readable; another vault's file is left alone. Only a cancelled ctx is an
// error.
func (s *Store) rewriteRetired(ctx context.Context) error {
	paths, err := secretFiles(s.fs)
	if err != nil {
		s.log.Warn("cannot rewrite secrets to the new vault key", "err", err)
		return nil
	}
	rewritten, failed := 0, 0
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("store.upgrade: %w", err)
		}
		done, err := s.rewriteFile(path)
		switch {
		case err != nil:
			s.log.Warn("cannot rewrite secret to the new vault key; it stays readable with the old key", "path", path, "err", err)
			failed++
		case done:
			rewritten++
		}
	}
	s.log.Info("secrets rewritten to the new vault key", "location", s.loc.String(), "rewritten", rewritten, "failed", failed)
	if failed > 0 {
		return nil
	}
	s.rewritePending = false
	if err := s.writeFormatMarker(); err != nil {
		s.log.Warn("cannot record the vault's format", "err", err)
	}
	return nil
}

// rewriteFile re-encrypts one file encrypted to the retired key to the vault
// key, and reports whether it did.
func (s *Store) rewriteFile(name string) (bool, error) {
	data, err := s.fs.ReadFile(name)
	if err != nil {
		return false, err
	}
	if !hasStanza(data, "X25519") {
		return false, nil
	}
	plaintext, err := crypto.Decrypt(s.retired, data)
	if err != nil {
		return false, nil //nolint:nilerr // another vault's file, or damaged: not this vault's to rewrite
	}
	return true, s.reencrypt(name, plaintext)
}

// migrateFile re-encrypts one format-1 secret to the vault key. It reports
// whether the file was rewritten. Already-migrated files are left alone, and
// files the passphrase cannot decrypt are recorded in s.skipped.
func (s *Store) migrateFile(passphrase, name string) (bool, error) {
	data, err := s.fs.ReadFile(name)
	if err != nil {
		return false, err
	}
	if probe, err := crypto.Decrypt(s.id, data); err == nil {
		crypto.Wipe(probe) // already migrated; the plaintext is not needed
		return false, nil
	}
	if !encryptedToPassphrase(data) {
		// Another vault's file, or damaged: no passphrase reads it.
		s.log.Warn("cannot migrate secret; left untouched", "path", name)
		s.skipped = append(s.skipped, name)
		return false, nil
	}

	plaintext, err := s.opts.decryptWithPassphrase(passphrase, data)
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
