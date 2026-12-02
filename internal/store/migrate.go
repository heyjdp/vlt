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
//  3. Keep the old key in vlt.retired.age, encrypted to the new key, and
//     the new key, wrapped as in the claim, in vlt.unconfirmed.age
//     (exclusively).
//  4. Check the claim, vlt.age, vlt.retired.age and vlt.unconfirmed.age
//     are still as written, then replace vlt.age with the new key. This is
//     the commit: before it the vault is format 2, after it format 3.
//  5. Write vlt.json (format 3, with secrets still to rewrite, and the time
//     of the commit) and delete the claim.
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
// commit) can still write the old key back after the commit. So the new
// key stays in vlt.unconfirmed.age until a later unlock, holding the lock
// at least confirmAfter after the commit, finds it still in vlt.age and
// removes the file (confirmUpgrade). Until then, an Open that finds an
// X25519 key in vlt.age and vlt.unconfirmed.age beside it:
//
//   - with the same passphrase, and the retired key the upgrade kept being
//     the one in vlt.age (holdUnconfirmed), reads with both keys and, once
//     it holds the lock, writes the new key back to vlt.age
//     (restoreUpgrade). Without the lock it saves with the key in vlt.age,
//     which the copy holding the lock may have. This also finishes an
//     upgrade that stopped between step 3 and its commit, with the key it
//     kept.
//   - when the older copy also changed the passphrase, opens with the
//     passphrase vlt.age now takes, reads what is still on the old key,
//     and reports the upgrade undone (ErrUpgradeUndone, Store.UpgradeUndone):
//     no new upgrade, no passphrase change, vlt.unconfirmed.age untouched.
//     The passphrase from before that change opens vlt.unconfirmed.age when
//     vlt.age refuses it (openUnconfirmed), which recovers everything and
//     puts the new key back under that passphrase.
//
// ChangePassphrase rewraps vlt.unconfirmed.age with vlt.age, so the old
// passphrase opens neither.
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
// post-quantum key (format 3); puts back an upgrade an older copy undid
// (restoreUpgrade); confirms an earlier one (confirmUpgrade); and finishes
// rewriting secrets still encrypted to the old key. Open calls it once it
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
	switch {
	case s.restoreKey != nil:
		if !s.restoreUpgrade() {
			return nil
		}
	case s.undone:
		s.log.Warn("vault key upgrade postponed: an older copy of vlt undid the last one", "location", s.loc.String())
		return nil
	case !s.id.PostQuantum() && s.migrated:
		// An older copy of vlt may be finishing the same format-1 migration,
		// and would put this key back in vlt.age after the commit.
		s.log.Info("vault key upgrade postponed to the next unlock, after a format-1 migration", "location", s.loc.String())
		return nil
	case !s.id.PostQuantum():
		if !s.commitNewKey(passphrase) {
			return nil
		}
	case s.confirmPending:
		s.confirmUpgrade()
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
// s.retired, and vlt.unconfirmed.age holds it until a later unlock confirms
// it.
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
	keptUnconfirmed := false
	abandon := func(why string, err error) bool {
		newKey.Zero()
		if keptUnconfirmed && s.unchanged(unconfirmedFile, wrapped) {
			if err := s.fs.Remove(unconfirmedFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
				s.log.Warn("cannot remove "+unconfirmedFile, "err", err)
			}
		}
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
	// Exclusive: one there is another upgrade's, which must not be lost.
	if err := s.fs.WriteFileExclusive(unconfirmedFile, wrapped); err != nil {
		return abandon("cannot keep the new key unconfirmed", err)
	}
	keptUnconfirmed = true
	if !s.unchanged(migratingFile, wrapped) || !s.unchanged(keyFile, s.wrappedKey) || !s.unchanged(retiredFile, retired) || !s.unchanged(unconfirmedFile, wrapped) {
		return abandon("the vault changed during the upgrade", nil)
	}
	if err := s.fs.WriteFileAtomic(keyFile, wrapped); err != nil {
		// If it was replaced after all (a lost reply), this Store's saves
		// with the old key are still read with the kept one, and the new
		// key must stay in vlt.unconfirmed.age: the next unlock then finds
		// it in one file or the other, and finishes the upgrade with it.
		keptUnconfirmed = false
		return abandon("cannot replace vlt.age", err)
	}

	// The Store has not been returned yet, so nothing else reads s.id.
	s.id, s.retired, s.wrappedKey, s.rewritePending = newKey, s.id, wrapped, true
	now := s.opts.clock()
	s.upgradedAt = &now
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

// holdUnconfirmed sets this Store up for a vault whose vlt.age holds an
// X25519 key (s.id) while vlt.unconfirmed.age (data) holds an upgrade's
// post-quantum key: an older copy put the old key back after the commit,
// or the upgrade stopped between keeping its keys and the commit. If the
// unconfirmed key opens with passphrase and the retired key it keeps is
// s.id, the Store reads with both and upgradeKey writes the new key back;
// otherwise the upgrade is undone for this Store (ErrUpgradeUndone). Either
// way, nothing is encrypted to the new key until it is back in vlt.age,
// since copies of vlt holding the key in vlt.age must read what this one
// saves.
func (s *Store) holdUnconfirmed(passphrase string, data []byte) {
	s.undone = true
	s.opts.kdf()
	next, err := crypto.UnwrapIdentity(passphrase, data)
	if err != nil || !next.PostQuantum() {
		if next != nil {
			next.Zero()
		}
		s.log.Warn("an older copy of vlt undid the vault's upgrade, and "+unconfirmedFile+" doesn't open with this passphrase",
			"location", s.loc.String(), "err", err)
		return
	}
	s.unconfirmed = next
	if _, err := s.fs.Stat(retiredFile); errors.Is(err, fs.ErrNotExist) {
		// Lost (or not copied): the old key is the one in vlt.age, and
		// restoreUpgrade keeps it again.
		s.undone, s.restoreKey, s.rekeepRetired = false, data, true
		return
	}
	retired := loadRetired(s.fs, next, s.log)
	if retired == nil {
		return
	}
	defer retired.Zero()
	if same, err := sameKey(retired, s.id); err != nil || !same {
		s.log.Warn("vlt.age holds an X25519 key the vault's upgrade didn't replace; the upgrade is left alone", "location", s.loc.String())
		return
	}
	s.undone, s.restoreKey = false, data
}

// openUnconfirmed opens a vault whose vlt.age (data) doesn't open with
// passphrase, but whose vlt.unconfirmed.age does: an older copy of vlt
// changed the passphrase while putting the old key back after an upgrade's
// commit, and this is the passphrase from before. The Store reads with the
// old key (from vlt.retired.age) and the new one, and upgradeKey writes the
// new key back to vlt.age, under this passphrase. It returns nil if there
// is no such file or it doesn't open.
func openUnconfirmed(fsys vaultFS, loc Location, passphrase string, data []byte, log *slog.Logger, o options) *Store {
	unconfirmed, err := readOptional(fsys, unconfirmedFile)
	if err != nil || unconfirmed == nil {
		return nil
	}
	o.kdf()
	next, err := crypto.UnwrapIdentity(passphrase, unconfirmed)
	if err != nil {
		return nil
	}
	if !next.PostQuantum() {
		next.Zero()
		return nil
	}
	s := newStore(next, fsys, loc, log, o)
	if retired := loadRetired(fsys, next, log); retired != nil {
		s.id, s.unconfirmed = retired, next
	}
	s.wrappedKey, s.restoreKey = data, unconfirmed
	log.Warn("unlocked with the passphrase from before an older copy of vlt changed it and undid the vault's upgrade; the upgrade is put back, with this passphrase",
		"location", loc.String())
	return s
}

// restoreUpgrade writes an upgrade's key (s.restoreKey) back to vlt.age,
// unless vlt.age changed since this Store read it, and reports whether it
// did. This Store then holds the new key, with the old one as s.retired.
func (s *Store) restoreUpgrade() bool {
	if !s.unchanged(keyFile, s.wrappedKey) {
		s.log.Warn("vault key upgrade not put back: vlt.age changed since unlock", "location", s.loc.String())
		return false
	}
	if s.rekeepRetired {
		retired, err := crypto.WrapIdentityToKey(s.unconfirmed, s.id)
		if err == nil {
			err = s.fs.WriteFileAtomic(retiredFile, retired)
		}
		if err != nil {
			s.log.Warn("vault key upgrade not put back: cannot keep the old key", "location", s.loc.String(), "err", err)
			return false
		}
	}
	if err := s.fs.WriteFileAtomic(keyFile, s.restoreKey); err != nil {
		// If it was replaced after all (a lost reply), what this Store
		// saves with the old key is read with the retired one.
		s.log.Warn("vault key upgrade not put back", "location", s.loc.String(), "err", err)
		return false
	}
	// The Store has not been returned yet, so nothing else reads s.id.
	if s.unconfirmed != nil {
		s.id, s.retired, s.unconfirmed = s.unconfirmed, s.id, nil
	}
	now := s.opts.clock()
	s.wrappedKey, s.restoreKey, s.upgradedAt = s.restoreKey, nil, &now
	s.rewritePending = s.retired != nil
	s.log.Warn("an older copy of vlt had put the vault's previous key back after its upgrade; the post-quantum key is back", "location", s.loc.String())
	if err := s.writeFormatMarker(); err != nil {
		s.log.Warn("cannot record the vault's format", "err", err)
	}
	return true
}

// confirmUpgrade removes vlt.unconfirmed.age once its upgrade committed at
// least confirmAfter ago: this later unlock found the post-quantum key
// still in vlt.age, so no older copy's write put the old key back. A time
// not recorded is recorded, and the wait starts from it.
func (s *Store) confirmUpgrade() {
	if s.upgradedAt == nil {
		// Not recorded (vlt.json couldn't be written at the commit, or was
		// lost): the hour starts now.
		now := s.opts.clock()
		s.upgradedAt = &now
		if err := s.writeFormatMarker(); err != nil {
			s.log.Warn("cannot record the vault's format", "err", err)
		}
		return
	}
	if s.opts.clock().Sub(*s.upgradedAt) < confirmAfter {
		return
	}
	if err := s.fs.Remove(unconfirmedFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.log.Warn("cannot remove "+unconfirmedFile, "err", err)
		return
	}
	s.confirmPending, s.upgradedAt = false, nil
	if err := s.writeFormatMarker(); err != nil {
		s.log.Warn("cannot record the vault's format", "err", err)
	}
	s.log.Info("vault key upgrade confirmed", "location", s.loc.String())
}

// moveUnconfirmed replaces vlt.unconfirmed.age, if there is one and this
// Store holds the post-quantum key, with wrapped, the vault key under the
// passphrase ChangePassphrase is about to set, so that the old passphrase
// will open neither file; and reports whether it did. It runs before
// vlt.age is replaced, so that a change cut short in between leaves the
// new passphrase opening the file, which then finishes the change, never
// the old one undoing it. One that can't be replaced is removed, giving up
// the way back from an older copy's write; one that can't be removed
// either refuses the change. A Store on an X25519 key leaves it alone: it
// is another copy's upgrade, which vlt.age no longer holds if that copy
// committed after this one read it.
func (s *Store) moveUnconfirmed(wrapped []byte) (bool, error) {
	if !s.id.PostQuantum() {
		return false, nil
	}
	if _, err := s.fs.Stat(unconfirmedFile); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	err := s.fs.WriteFileAtomic(unconfirmedFile, wrapped)
	if err == nil {
		return true, nil
	}
	if writeUncertain(err) {
		return false, err
	}
	if rmErr := s.fs.Remove(unconfirmedFile); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
		return false, fmt.Errorf("%s holds the vault key under the old passphrase and can't be replaced: %w", unconfirmedFile, err)
	}
	s.log.Warn("cannot move "+unconfirmedFile+" to the new passphrase; removed it", "err", err)
	return false, nil
}

// unmoveUnconfirmed puts vlt.unconfirmed.age back to data, vlt.age as it
// still is, after replacing vlt.age failed with err, if moveUnconfirmed
// moved it. If that fails too, the change is reported uncertain: the new
// passphrase opens the file, and the next unlock with it finishes the
// change.
func (s *Store) unmoveUnconfirmed(moved bool, data []byte, err error) error {
	if !moved || writeUncertain(err) {
		return err
	}
	if putErr := s.fs.WriteFileAtomic(unconfirmedFile, data); putErr != nil {
		return uncertainWriteError{err: fmt.Errorf("%w; and %s, already under the new passphrase, can't be put back: %w", err, unconfirmedFile, putErr)}
	}
	return err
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
