package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"syscall"

	"github.com/heyjdp/vlt/internal/crypto"
)

// Vault-level files in the vault root. Group directories hold the secrets.
const (
	// keyFile holds the vault key, encrypted to the passphrase (formats 2
	// and 3), or the encrypted word "unlocked" (legacy format 1).
	keyFile = "vlt.age"
	// formatFile records the on-disk format version.
	formatFile = "vlt.json"
	// migratingFile holds the new wrapped vault key while a vault is being
	// migrated to it (from format 1 or 2). Its presence means a migration is
	// in progress.
	migratingFile = "vlt.migrating.age"
	// retiredFile holds a vault's previous, X25519 vault key, encrypted to
	// its post-quantum vault key, once a format upgrade has replaced it (see
	// migrate.go): files still encrypted to it stay readable.
	retiredFile = "vlt.retired.age"
	// keyCopyFile holds a copy of an upgraded vault's post-quantum key,
	// wrapped to the passphrase as vlt.age holds it. Older vlt never writes
	// it, so a key one of them puts back in vlt.age can be undone (see
	// migrate.go).
	keyCopyFile = "vlt.keycopy.age"
	// legacySentinel is the plaintext of a format-1 vlt.age.
	legacySentinel = "unlocked"
	// legacyProbeLimit caps how many secret files Open tries when proving a
	// passphrase against a format-1 vault that has lost its vlt.age.
	legacyProbeLimit = 3
)

// FormatVersion is the on-disk format this build writes: secrets encrypted
// to a post-quantum vault key (age's hybrid ML-KEM-768 + X25519).
const FormatVersion = 3

// legacyKeyFormat is the format of a vault whose key is X25519 (vlt 0.1 to
// 0.3). Open upgrades it to FormatVersion (see migrate.go).
const legacyKeyFormat = 2

// formatOf returns the format of a vault whose key is id.
func formatOf(id *crypto.Identity) int {
	if id.PostQuantum() {
		return FormatVersion
	}
	return legacyKeyFormat
}

// ErrWrongPassphrase is returned when the passphrase cannot decrypt vlt.age.
var ErrWrongPassphrase = crypto.ErrWrongPassphrase

// ErrVaultNotFound is returned by Open when the location holds no vault.
var ErrVaultNotFound = errors.New("vault not found")

// ErrVaultExists is returned by Create and CopyTo when the target location
// already holds a vault or secret files, except, for CopyTo, an unfinished
// copy of the same vault, which it finishes.
var ErrVaultExists = errors.New("vault already exists")

// ErrNotAFolder is returned by Exists and Create when the location is a
// file, not a folder.
var ErrNotAFolder = errors.New("the vault location is a file, not a folder")

// ErrStaleCopy is returned by CopyTo when the target location holds an
// unfinished copy of this vault that no longer matches it: the vault changed
// after that copy was cut short. It matches ErrVaultExists too. Deleting
// that copy and copying again starts afresh.
var ErrStaleCopy error = staleCopyError{}

// staleCopyError is ErrStaleCopy's type, which matches ErrVaultExists.
type staleCopyError struct{}

func (staleCopyError) Error() string {
	return "location holds an unfinished copy of this vault that no longer matches it"
}

// Is reports that a stale copy is also a vault that exists.
func (staleCopyError) Is(target error) bool { return target == ErrVaultExists }

// ErrKeyMissing is returned by Open when a vault has lost vlt.age,
// or is a move stopped before vlt.age was copied. Restore vlt.age from a
// backup, or copy the vault there again.
var ErrKeyMissing = errors.New("vault key file vlt.age is missing")

// ErrUnsupportedFormat is returned by Open for a vault written by a newer
// version of vlt.
var ErrUnsupportedFormat = errors.New("vault format is newer than this version of vlt supports")

// Option configures Create and Open.
type Option func(*options)

// options holds the settings Options apply.
type options struct {
	workFactor int
	// dial, when set, replaces the ssh client for remote locations. It
	// exists so tests can serve SFTP in-process.
	dial dialFunc
	// onKDF, when set, is called before every scrypt derivation. It exists
	// so internal tests can count derivations.
	onKDF func()
	// wrapFS, when set, wraps the location's storage. It exists so internal
	// tests can inject faults into Open and Create.
	wrapFS func(vaultFS) vaultFS
}

// WithWorkFactor sets the scrypt work factor (log2 N) used when wrapping the
// vault key. The default is crypto.DefaultWorkFactor; lower values are for
// tests only.
func WithWorkFactor(logN int) Option {
	return func(o *options) { o.workFactor = logN }
}

// withDial replaces the ssh client for remote locations (tests only).
func withDial(d dialFunc) Option {
	return func(o *options) { o.dial = d }
}

// withFS wraps the location's storage (tests only).
func withFS(wrap func(vaultFS) vaultFS) Option {
	return func(o *options) { o.wrapFS = wrap }
}

func buildOptions(opts []Option) options {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// kdf records a scrypt derivation for instrumentation.
func (o options) kdf() {
	if o.onKDF != nil {
		o.onKDF()
	}
}

// decryptWithPassphrase runs crypto.DecryptWithPassphrase (one scrypt).
func (o options) decryptWithPassphrase(passphrase string, data []byte) ([]byte, error) {
	o.kdf()
	return crypto.DecryptWithPassphrase(passphrase, data) // callers wrap
}

// wrap runs crypto.WrapIdentity (one scrypt) at the configured work factor.
func (o options) wrap(passphrase string, id *crypto.Identity) ([]byte, error) {
	o.kdf()
	return crypto.WrapIdentity(passphrase, id, o.workFactor) // callers wrap
}

// formatMarker is the JSON schema of vlt.json.
type formatMarker struct {
	Format int `json:"format"`
	// Rewrite records that an upgrade has secrets left to rewrite from the
	// old key to the new one (see migrate.go). Older vlt ignores it.
	Rewrite bool `json:"rewrite,omitempty"`
}

// Exists reports whether location holds a vault: a wrapped key or legacy
// sentinel, an in-progress migration, a format marker, a retired key or a
// key copy, or any secret file.
// A location for which Exists is true must be opened, never created over.
// A missing directory is not an error; a location that is a file is
// ErrNotAFolder. Any other error (permission denied on
// the directory or a group directory, a server that cannot be reached) is
// returned, because "cannot tell" must not be treated as "no vault" and lead
// to creating one over existing secrets.
func Exists(ctx context.Context, location string, opts ...Option) (bool, error) {
	fsys, _, err := openLocation(ctx, location, buildOptions(opts))
	if err != nil {
		return false, fmt.Errorf("store.Exists: %w", err)
	}
	defer func() { _ = fsys.Close() }()
	exists, err := existsIn(fsys)
	if err != nil {
		return false, fmt.Errorf("store.Exists: %w", err)
	}
	return exists, nil
}

// existsIn is Exists for open storage. A location that is a file is
// refused first: looking inside it fails as "not a directory" on Unix but as
// "not found" on Windows, which would read as an empty location.
func existsIn(fsys vaultFS) (bool, error) {
	if info, err := fsys.Stat("."); err == nil && !info.IsDir() {
		return false, ErrNotAFolder
	}
	for _, name := range []string{keyFile, migratingFile, formatFile, retiredFile, keyCopyFile} {
		_, err := fsys.Stat(name)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return false, err
		}
	}
	paths, err := secretFiles(fsys)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return len(paths) > 0, nil
}

// Create initialises a new vault at location: it generates a random vault
// key, stores it encrypted to passphrase in vlt.age, and writes the format
// marker. It returns ErrVaultExists if the location already holds a vault or
// secret files, and ErrNotAFolder if it is a file. Like Open, it takes the
// vault's lock file before returning (see OpenElsewhere).
func Create(ctx context.Context, location, passphrase string, log *slog.Logger, opts ...Option) (*Store, error) {
	o := buildOptions(opts)
	fsys, loc, err := openLocation(ctx, location, o)
	if err != nil {
		return nil, fmt.Errorf("store.Create: %w", err)
	}
	s, err := create(fsys, loc, passphrase, log, o)
	if err != nil {
		_ = fsys.Close()
		return nil, err
	}
	s.lock(ctx)
	return s, nil
}

func create(fsys vaultFS, loc Location, passphrase string, log *slog.Logger, o options) (*Store, error) {
	exists, err := existsIn(fsys)
	if err != nil {
		return nil, fmt.Errorf("store.Create: %w", err)
	}
	if exists {
		return nil, fmt.Errorf("store.Create %q: %w", loc, ErrVaultExists)
	}
	if err := fsys.MkdirAll("."); err != nil {
		return nil, fmt.Errorf("store.Create: %w", err)
	}

	id, err := crypto.GenerateIdentity()
	if err != nil {
		return nil, fmt.Errorf("store.Create: %w", err)
	}
	wrapped, err := o.wrap(passphrase, id)
	if err != nil {
		id.Zero()
		return nil, fmt.Errorf("store.Create: %w", err)
	}

	s := newStore(id, fsys, loc, log, o)
	// Exclusive: another instance creating a vault here at the same moment
	// must not have its vlt.age replaced.
	err = fsys.WriteFileExclusive(keyFile, wrapped)
	if errors.Is(err, fs.ErrExist) {
		id.Zero()
		return nil, fmt.Errorf("store.Create %q: %w", loc, ErrVaultExists)
	}
	if err != nil {
		id.Zero()
		return nil, fmt.Errorf("store.Create: write key: %w", err)
	}
	if err := s.writeFormatMarker(); err != nil {
		id.Zero()
		return nil, fmt.Errorf("store.Create: %w", err)
	}

	log.Info("vault created", "location", loc.String(), "format", FormatVersion)
	return s, nil
}

// Open unlocks the vault at location with passphrase, reading the vault key
// from vlt.age. A vault in the current format costs exactly one scrypt
// derivation. A format-2 vault (an X25519 vault key) is upgraded to a
// post-quantum key once Open holds its lock, costing one more scrypt and a
// rewrite of every secret, once (see migrate.go); while another copy of vlt
// has it open, or in the Open that finished a format-1 migration, it is
// left as it is, for a later unlock. An upgrade that can't be made or
// finished is logged and left for a later unlock; it
// fails Open only if ctx is cancelled. A copy of the new key is kept in
// vlt.keycopy.age, so that an older copy of vlt that puts the old key
// back in vlt.age is undone, as migrate.go describes (see
// Store.UpgradeReport). A legacy format-1 vault is migrated
// in place first, costing about one scrypt per secret, once; an
// interrupted one is resumed, and one that fails fails Open. Open returns
// ErrWrongPassphrase if the
// passphrase is incorrect, ErrVaultNotFound if the location holds no vault,
// ErrKeyMissing if a vault has lost vlt.age, and ErrUnsupportedFormat for a
// newer format. For a vault on a server it keeps the connection open until
// Close.
//
// Before returning, Open records in the vault's lock file (vlt.lock) that
// this Store has it open, until Close. A vault another copy of vlt has open
// is still opened, without taking its lock: OpenElsewhere says so, and
// TakeOver takes the lock over. A lock that cannot be written is logged
// and does not stop Open.
func Open(ctx context.Context, location, passphrase string, log *slog.Logger, opts ...Option) (*Store, error) {
	o := buildOptions(opts)
	fsys, loc, err := openLocation(ctx, location, o)
	if err != nil {
		return nil, fmt.Errorf("store.Open: %w", err)
	}
	s, err := open(ctx, fsys, loc, passphrase, log, o)
	if err != nil {
		_ = fsys.Close()
		return nil, err
	}
	s.lock(ctx)
	if err := s.upgradeKey(ctx, passphrase); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func open(ctx context.Context, fsys vaultFS, loc Location, passphrase string, log *slog.Logger, o options) (*Store, error) {
	format, err := readMarker(fsys)
	if err != nil {
		return nil, fmt.Errorf("store.Open: %w", err)
	}
	if format.Format > FormatVersion {
		return nil, fmt.Errorf("store.Open: format %d: %w", format.Format, ErrUnsupportedFormat)
	}

	// The vault key is always read from vlt.age. vlt.migrating.age is used
	// only to resume a format-1 migration, while vlt.age holds the legacy
	// sentinel or is missing; with a key in vlt.age, it is a claim left by
	// an upgrade, which upgradeKey removes.
	data, err := fsys.ReadFile(keyFile)
	if errors.Is(err, fs.ErrNotExist) {
		if staged, err := readMigrating(fsys); err != nil || staged != nil {
			return resumeOrFail(ctx, fsys, loc, passphrase, staged, err, log, o)
		}
		return openWithoutKeyFile(ctx, fsys, loc, passphrase, format.Format, log, o)
	}
	if err != nil {
		return nil, fmt.Errorf("store.Open: %w", err)
	}

	plaintext, err := o.decryptWithPassphrase(passphrase, data)
	if errors.Is(err, crypto.ErrWrongPassphrase) {
		if s := openKeyCopy(fsys, loc, passphrase, data, log, o); s != nil {
			return s, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("store.Open: %w", err)
	}

	switch {
	case crypto.IsSecretKey(plaintext):
		id, err := crypto.ParseIdentity(plaintext)
		if err != nil {
			return nil, fmt.Errorf("store.Open: %w", err)
		}
		s := newStore(id, fsys, loc, log, o)
		s.wrappedKey = data
		switch {
		case id.PostQuantum():
			s.retired = loadRetired(fsys, id, log)
			s.rewritePending = format.Rewrite
		default:
			keyCopy, err := readOptional(fsys, keyCopyFile)
			if err != nil {
				// Not knowing doesn't stop the unlock; an upgrade's
				// exclusive write of it fails.
				log.Warn("cannot read "+keyCopyFile, "err", err)
			}
			if keyCopy != nil {
				// An upgrade kept its key, and vlt.age holds an X25519 key.
				s.holdKeyCopy(passphrase, keyCopy)
				return s, nil
			}
		}
		if format.Format != formatOf(id) {
			// vlt.json is missing or stale (lost, or not copied, or an
			// upgrade stopped just after its commit); restore it. After an
			// upgrade, a rewrite may be left to do.
			s.rewritePending = s.rewritePending || s.retired != nil
			if err := s.writeFormatMarker(); err != nil {
				s.ZeroKey()
				return nil, fmt.Errorf("store.Open: %w", err)
			}
		}
		return s, nil

	case string(plaintext) == legacySentinel:
		crypto.Wipe(plaintext)
		staged, err := readMigrating(fsys)
		if err != nil || staged != nil {
			return resumeOrFail(ctx, fsys, loc, passphrase, staged, err, log, o)
		}
		return beginMigration(ctx, fsys, loc, passphrase, log, o)

	default:
		crypto.Wipe(plaintext)
		return nil, fmt.Errorf("store.Open: %w", fmt.Errorf("%s has unrecognised contents", keyFile))
	}
}

// readMigrating returns vlt.migrating.age, or nil if there is none.
func readMigrating(fsys vaultFS) ([]byte, error) {
	return readOptional(fsys, migratingFile)
}

// readOptional returns the vault-level file name, or nil if there is none.
func readOptional(fsys vaultFS, name string) ([]byte, error) {
	data, err := fsys.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// resumeOrFail resumes the format-1 migration staged in vlt.migrating.age,
// or returns the error reading it.
func resumeOrFail(ctx context.Context, fsys vaultFS, loc Location, passphrase string, staged []byte, err error, log *slog.Logger, o options) (*Store, error) {
	if err != nil {
		return nil, fmt.Errorf("store.Open: %w", err)
	}
	return resumeMigration(ctx, fsys, loc, passphrase, staged, log, o)
}

// openWithoutKeyFile handles a directory that has no vlt.age. Format-1 vaults
// copied by early versions of vlt lost their sentinel; if any secret decrypts
// with passphrase, the passphrase is proven and the vault is migrated.
func openWithoutKeyFile(ctx context.Context, fsys vaultFS, loc Location, passphrase string, format int, log *slog.Logger, o options) (*Store, error) {
	if format >= legacyKeyFormat {
		return nil, fmt.Errorf("store.Open %q: %w", loc, ErrKeyMissing)
	}
	paths, err := secretFiles(fsys)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("store.Open: %w", err)
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("store.Open %q: %w", loc, ErrVaultNotFound)
	}

	passphraseFiles := 0
	for i, path := range paths {
		if i == legacyProbeLimit {
			break
		}
		data, err := fsys.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("store.Open: %w", err)
		}
		if !encryptedToPassphrase(data) {
			continue // a format-2 or 3 secret, encrypted to a vault key
		}
		passphraseFiles++
		plaintext, err := o.decryptWithPassphrase(passphrase, data)
		if errors.Is(err, crypto.ErrWorkFactorTooHigh) {
			// Not a wrong passphrase: say why, rather than let it read as one.
			return nil, fmt.Errorf("store.Open: %w", err)
		}
		if err != nil {
			continue
		}
		isSecret := isSecretEnvelope(plaintext)
		crypto.Wipe(plaintext)
		if !isSecret {
			continue // another vault's sentinel or key proves nothing about this folder
		}
		log.Info("format-1 vault without vlt.age; passphrase verified against a secret", "location", loc.String())
		return beginMigration(ctx, fsys, loc, passphrase, log, o)
	}
	if passphraseFiles == 0 {
		// Only vault-key secrets: a format-2 or 3 vault that lost both
		// vlt.age and vlt.json. No passphrase can open it, so don't call it wrong.
		return nil, fmt.Errorf("store.Open %q: %w", loc, ErrKeyMissing)
	}
	return nil, fmt.Errorf("store.Open: %w", ErrWrongPassphrase)
}

// encryptedToPassphrase reports whether an age file has a scrypt
// (passphrase) recipient stanza in its header, as format-1 secrets do.
// Secrets encrypted to a vault key have only that key's stanza: X25519
// (format 2) or mlkem768x25519 (format 3).
func encryptedToPassphrase(data []byte) bool {
	return hasStanza(data, "scrypt")
}

// hasStanza reports whether an age file's header has a recipient stanza of
// the given type.
func hasStanza(data []byte, typ string) bool {
	header, _, _ := bytes.Cut(data, []byte("\n---"))
	return bytes.Contains(header, []byte("\n-> "+typ+" "))
}

// Change says how a change to the vault ended (see ChangeOf). The zero
// Change is not an outcome.
type Change int

const (
	// Unchanged means the vault is as it was before the change.
	Unchanged Change = iota + 1
	// Changed means the change took effect.
	Changed
	// MaybeChanged means whether the change took effect is not known. Its
	// write was made or sent but not confirmed: the server's reply to the
	// rename that replaces the file was lost, or a local rename was made
	// but could not be made durable.
	MaybeChanged
)

// ChangeError is a change to the vault that failed: Change says whether the
// vault is as it was (Unchanged) or may have changed all the same
// (MaybeChanged), and Err why it failed. Its text is Err's.
type ChangeError struct {
	Change Change
	Err    error
}

// Error returns Err's text.
func (e *ChangeError) Error() string { return e.Err.Error() }

// Unwrap returns Err.
func (e *ChangeError) Unwrap() error { return e.Err }

// ChangeOf says how the change that returned err ended: Changed for nil,
// Unchanged for a *ChangeError that says so, and MaybeChanged for any other
// error, since an error that does not say leaves the vault's state unknown.
func ChangeOf(err error) Change {
	if err == nil {
		return Changed
	}
	var ce *ChangeError
	if errors.As(err, &ce) && ce.Change == Unchanged {
		return Unchanged
	}
	return MaybeChanged
}

// ChangePassphrase re-encrypts the vault key from oldPass to newPass. Only
// vlt.age is rewritten, atomically, so an interrupted change leaves the old
// passphrase working. It returns nil once the change took effect, and
// otherwise a *ChangeError that says whether the vault changed (ChangeOf):
//
//   - Unchanged for every failure before vlt.age is replaced: an upgrade
//     an older copy undid (ErrUpgradeUndone), or whose key this Store has
//     yet to put back in vlt.age, a wrong
//     oldPass (ErrWrongPassphrase), ctx cancelled (checked just before the
//     write), the vault key zeroed by ZeroKey or Close (ErrClosed), a
//     vlt.age that can't be read, holds another vault's key or was
//     replaced by another copy meanwhile (errKeyFileChanged), a server
//     that can't be reached or a connection lost before the rename is sent,
//     and a write the storage refused.
//   - MaybeChanged when the rename replacing vlt.age was sent to the server
//     and the connection was lost before its reply (ErrConnectionLost), or
//     was made on this computer but the folder could not be synced. Either
//     passphrase may then unlock the vault.
func (s *Store) ChangePassphrase(ctx context.Context, oldPass, newPass string) error {
	err := s.changePassphrase(ctx, oldPass, newPass)
	if err == nil {
		s.log.Info("passphrase changed", "location", s.loc.String())
		return nil
	}
	change := Unchanged
	if writeUncertain(err) {
		change = MaybeChanged
	}
	return &ChangeError{Change: change, Err: fmt.Errorf("store.ChangePassphrase: %w", err)}
}

// changePassphrase is ChangePassphrase's work. A vault key zeroed meanwhile
// is ErrClosed.
func (s *Store) changePassphrase(ctx context.Context, oldPass, newPass string) error {
	switch {
	case s.undone:
		return ErrUpgradeUndone
	case s.restoreKey != nil:
		return errRestorePending
	}
	data, err := s.fs.ReadFile(keyFile)
	if err != nil {
		return err
	}
	s.opts.kdf()
	current, err := crypto.UnwrapIdentity(oldPass, data)
	if err != nil {
		return err
	}
	defer current.Zero()

	same, err := sameKey(current, s.id)
	if err != nil {
		return closedIfZeroed(err)
	}
	if !same {
		return errors.New("vlt.age does not hold this vault's key")
	}

	wrapped, err := s.opts.wrap(newPass, s.id)
	if err != nil {
		return closedIfZeroed(err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Another copy may have replaced vlt.age during the two derivations
	// (an older vlt changing the passphrase, or an upgrade): writing over it
	// would undo that, or bring back a key the vault no longer uses.
	if !s.unchanged(keyFile, data) {
		return errKeyFileChanged
	}
	moved, err := s.moveKeyCopy(wrapped)
	if err != nil {
		return err
	}
	if err := s.fs.WriteFileAtomic(keyFile, wrapped); err != nil {
		return s.unmoveKeyCopy(moved, data, err)
	}
	// A claim left by an upgrade that stopped after its commit holds the
	// vault key wrapped to the old passphrase; it must not outlive it.
	s.removeStaleClaim()
	if s.id.PostQuantum() {
		// Nothing removes a key copy, and an upgrade starts only from an
		// X25519 key, so none can appear after moveKeyCopy looked.
		return nil
	}
	// An upgrade writes its key copy before its commit: one there now means
	// another copy may have committed just before this write, which then
	// put the old key back, and its key copy's passphrase would undo this
	// change.
	if _, err := s.fs.Stat(keyCopyFile); !errors.Is(err, fs.ErrNotExist) {
		return uncertainWriteError{err: ErrUpgradedMeanwhile}
	}
	return nil
}

// ErrUpgradedMeanwhile is a passphrase change, by a copy of vlt still on the
// vault's X25519 key, that may have met another copy's upgrade to a
// post-quantum key committed while it was made. It matches MaybeChanged
// (see ChangeOf). If the upgrade committed, the current passphrase
// unlocks the vault and puts the upgrade back, with that passphrase; if
// not, the new passphrase unlocks it.
var ErrUpgradedMeanwhile = errors.New("another copy of vlt may have upgraded the vault while the passphrase was being changed")

// errRestorePending refuses a passphrase change, and a save that would use
// a key vlt.age doesn't hold, while an upgrade's key is still to be written
// back to vlt.age (see Store.restoreKey).
var errRestorePending = errors.New("the vault's upgrade to a post-quantum key isn't finished; quit older copies of vlt, lock the vault, unlock it again and try again")

// errKeyFileChanged refuses a passphrase change when vlt.age changed while
// it was being made.
var errKeyFileChanged = errors.New("another copy of vlt changed the vault key file meanwhile; lock the vault, unlock it again and try again")

// closedIfZeroed is ErrClosed for err if err says the vault key was zeroed
// (the Store was closed, or its key zeroed, meanwhile), and err otherwise.
func closedIfZeroed(err error) error {
	if errors.Is(err, crypto.ErrIdentityZeroed) {
		return ErrClosed
	}
	return err
}

// ZeroKey zeroes the vault key at once, without touching the vault's
// storage: the Store can no longer read or write secrets. Close is still
// needed to release the lock file and the connection.
func (s *Store) ZeroKey() {
	s.id.Zero()
	for _, key := range []*crypto.Identity{s.retired, s.pqKey} {
		if key != nil {
			key.Zero()
		}
	}
}

// Close zeroes the vault key at once, then releases the vault's lock file
// (if this Store holds it; a TakeOver still running is waited for first,
// and none starts after Close) and, for a vault on a server, ends the
// connection. That cleanup is done before Close returns, for a local vault
// and a remote one alike, so Close can block on storage that stops
// answering (a network folder, a server that has gone away): callers that
// must not wait, such as the UI's session, call ZeroKey and run Close on
// another goroutine. Closed reports when it has finished. The Store must
// not be used after Close; calling Close again returns once the first
// call has finished.
func (s *Store) Close() {
	s.ZeroKey()
	s.closeOnce.Do(func() {
		s.refuseTakeOvers()
		s.takeOvers.Wait()
		s.releaseLock()
		if err := s.fs.Close(); err != nil {
			s.log.Warn("closing the vault's connection", "err", err)
		}
		close(s.closed)
	})
}

// Closed is closed once Close has released the lock and the connection.
func (s *Store) Closed() <-chan struct{} {
	return s.closed
}

// UndoneReason says why a Store can't put back an upgrade an older copy of
// vlt undid (see UpgradeReport).
type UndoneReason int

const (
	// NotUndone means the upgrade isn't undone, or this Store put it back.
	NotUndone UndoneReason = iota
	// UndoneOtherPassphrase means the key copy doesn't open with the passphrase
	// vlt.age takes. An older copy changed the passphrase; the passphrase
	// from before that change puts the upgrade back.
	UndoneOtherPassphrase
	// UndoneNoRetiredKey means the Store was unlocked with the passphrase from before an
	// older copy's change, but vlt.retired.age is missing or can't be
	// read, so secrets on the previous key can only be read with the
	// passphrase vlt.age takes now.
	UndoneNoRetiredKey
	// UndoneOtherKey means vlt.age holds an X25519 key other than the one the
	// upgrade replaced, or a secret is encrypted to one (see
	// UpgradeReport.BlockedBy), which only vlt.age may still hold.
	UndoneOtherKey
)

// UpgradeReport says what the format upgrade did, or couldn't do, when a
// Store was opened. The zero value reports nothing to tell.
type UpgradeReport struct {
	// Skipped lists legacy secret files, relative to the vault, that a
	// format-1 migration could not decrypt with the passphrase and left
	// untouched.
	Skipped []string
	// Reason is NotUndone, or why this Store can't put back the vault's
	// upgrade to a post-quantum key, which an older copy of vlt (0.1 to
	// 0.3) undid by putting the previous key back in vlt.age. While it is
	// undone, some secrets can't be read (ErrUpgradeUndone) and the
	// passphrase can't be changed.
	Reason UndoneReason
	// BlockedBy is, when Reason is UndoneOtherKey because a secret file is
	// encrypted to an X25519 key other than the one the upgrade replaced,
	// that file, relative to the vault; otherwise "". vlt won't put the
	// upgrade back over vlt.age, which may be the only file holding that
	// key.
	BlockedBy string
}

// Undone reports whether the upgrade is undone (Reason isn't NotUndone).
func (r UpgradeReport) Undone() bool {
	return r.Reason != NotUndone
}

// UpgradeReport returns what the format upgrade did, or couldn't do, when
// s was opened.
func (s *Store) UpgradeReport() UpgradeReport {
	r := UpgradeReport{Skipped: slices.Clone(s.skipped)}
	if s.undone {
		r.Reason, r.BlockedBy = s.undoneWhy, s.undoneBy
		if r.Reason == NotUndone {
			// Undone without a recorded reason: report it, with the
			// advice for the most likely one, rather than hide it.
			r.Reason = UndoneOtherPassphrase
		}
	}
	return r
}

// loadRetired returns the vault's previous key, kept in vlt.retired.age
// encrypted to id, or nil if it has none. One that can't be read is logged:
// only files still encrypted to it are lost with it.
func loadRetired(fsys vaultFS, id *crypto.Identity, log *slog.Logger) *crypto.Identity {
	data, err := fsys.ReadFile(retiredFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		var old *crypto.Identity
		if old, err = crypto.UnwrapIdentityWithKey(id, data); err == nil {
			return old
		}
	}
	log.Warn("cannot read the vault's previous key; files still encrypted to it can't be opened", "file", retiredFile, "err", err)
	return nil
}

// sameKey reports whether two identities share a public key.
func sameKey(a, b *crypto.Identity) (bool, error) {
	pa, err := a.PublicKey()
	if err != nil {
		return false, err
	}
	pb, err := b.PublicKey()
	if err != nil {
		return false, err
	}
	return pa == pb, nil
}

// readFormat returns the format recorded in vlt.json, or 0 if absent.
func readFormat(fsys vaultFS) (int, error) {
	m, err := readMarker(fsys)
	return m.Format, err
}

// readMarker returns vlt.json, or a zero marker if absent.
func readMarker(fsys vaultFS) (formatMarker, error) {
	var m formatMarker
	data, err := fsys.ReadFile(formatFile)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("%w (in %s)", err, formatFile)
	}
	return m, nil
}

// writeFormatMarker writes vlt.json for the format of this Store's vault
// key: 3, or 2 for a legacy key that upgradeKey has yet to replace; and
// whether an upgrade has secrets left to rewrite.
func (s *Store) writeFormatMarker() error {
	data, err := json.Marshal(formatMarker{Format: formatOf(s.id), Rewrite: s.rewritePending && s.id.PostQuantum()})
	if err != nil {
		return fmt.Errorf("marshal format marker: %w", err)
	}
	if err := s.fs.WriteFileAtomic(formatFile, append(data, '\n')); err != nil {
		return fmt.Errorf("write format marker: %w", err)
	}
	return nil
}
