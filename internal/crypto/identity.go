// Package crypto provides age-based encryption primitives for the vlt secret manager.
//
// A vault is protected by a single random age identity (the vault key).
// Secrets are encrypted to that key, which is cheap. The vault key itself is
// stored encrypted to the user's passphrase with age's scrypt recipient, so
// unlocking costs exactly one scrypt derivation regardless of vault size.
//
// New vault keys are post-quantum: age's hybrid ML-KEM-768 + X25519 keys
// (AGE-SECRET-KEY-PQ-1...). Vaults made by vlt 0.1 to 0.3 have an X25519
// key (AGE-SECRET-KEY-1...), which this package still reads so that the
// store can move their secrets to a post-quantum key.
package crypto

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"

	"filippo.io/age"
	"github.com/awnumar/memguard"
)

// ErrWrongPassphrase is returned when a passphrase cannot decrypt a wrapped key.
var ErrWrongPassphrase = errors.New("wrong passphrase")

// ErrIdentityZeroed is returned when an Identity is used after Zero.
var ErrIdentityZeroed = errors.New("identity has been zeroed")

// errEmptyPassphrase is returned for an empty passphrase.
var errEmptyPassphrase = errors.New("passphrase cannot be empty")

// DefaultWorkFactor is the scrypt work factor (log2 N) used to wrap the vault
// key: N = 2^18 with r = 8 costs 256 MiB and roughly a second per derivation.
const DefaultWorkFactor = 18

// MaxWorkFactor is the highest scrypt work factor DecryptWithPassphrase
// accepts: 2^20 costs 1 GiB and a few seconds. Whoever can write vlt.age (a
// server, a shared folder) could otherwise set one that takes gigabytes of
// memory and many seconds for every unlock, or for every file a migration
// reads. vlt writes DefaultWorkFactor.
const MaxWorkFactor = 20

// ErrWorkFactorTooHigh is returned for a file whose scrypt work factor is
// above MaxWorkFactor; no key derivation is run for it.
var ErrWorkFactorTooHigh = errors.New("the passphrase-protected file asks for more key-derivation work than vlt allows")

// Encoded secret key prefixes: age's X25519 keys, and its hybrid
// post-quantum (ML-KEM-768 + X25519) keys.
const (
	x25519KeyPrefix = "AGE-SECRET-KEY-1"
	hybridKeyPrefix = "AGE-SECRET-KEY-PQ-1"
)

// Identity is a vault key: an age identity whose encoded secret key is held
// in a memguard LockedBuffer (mlock'd, guard pages). Zero destroys that
// buffer when the vault is locked. Protection is best-effort: age's parsed
// identity, and transient string copies made while parsing and generating,
// live on the ordinary Go heap until garbage-collected, and Go provides no
// way to wipe them.
type Identity struct {
	// postQuantum and publicKey are set once, by ParseIdentity.
	postQuantum bool
	publicKey   string

	// mu guards buf, parsed and recipient; parsed is nil once zeroed.
	mu        sync.Mutex
	buf       *memguard.LockedBuffer
	parsed    age.Identity
	recipient age.Recipient
}

// GenerateIdentity creates a new random vault key. It is post-quantum.
func GenerateIdentity() (*Identity, error) {
	h, err := age.GenerateHybridIdentity()
	if err != nil {
		return nil, fmt.Errorf("crypto.GenerateIdentity: %w", err)
	}
	return ParseIdentity([]byte(h.String()))
}

// ParseIdentity builds a vault key from an "AGE-SECRET-KEY-PQ-1..." or a
// legacy "AGE-SECRET-KEY-1..." string. secretKey is moved into a
// LockedBuffer and the caller's slice is wiped.
func ParseIdentity(secretKey []byte) (*Identity, error) {
	buf := memguard.NewBufferFromBytes(secretKey)
	id, err := parseKey(string(buf.Bytes()))
	if err != nil {
		buf.Destroy()
		return nil, fmt.Errorf("crypto.ParseIdentity: %w", err)
	}
	id.buf = buf
	return id, nil
}

// parseKey parses an encoded secret key of either kind, without its buffer.
func parseKey(s string) (*Identity, error) {
	if strings.HasPrefix(s, hybridKeyPrefix) {
		h, err := age.ParseHybridIdentity(s)
		if err != nil {
			return nil, err
		}
		r := h.Recipient()
		return &Identity{postQuantum: true, publicKey: r.String(), parsed: h, recipient: r}, nil
	}
	x, err := age.ParseX25519Identity(s)
	if err != nil {
		return nil, err
	}
	r := x.Recipient()
	return &Identity{publicKey: r.String(), parsed: x, recipient: r}, nil
}

// PostQuantum reports whether the vault key is a hybrid post-quantum key.
// A legacy X25519 key is not: files encrypted to it could be decrypted by
// a future quantum computer.
func (id *Identity) PostQuantum() bool {
	return id.postQuantum
}

// PublicKey returns the key's public recipient, "age1pq1..." or (legacy)
// "age1...", which tells two vault keys apart.
func (id *Identity) PublicKey() (string, error) {
	id.mu.Lock()
	defer id.mu.Unlock()
	if id.parsed == nil {
		return "", fmt.Errorf("crypto.Identity.PublicKey: %w", ErrIdentityZeroed)
	}
	return id.publicKey, nil
}

// identity returns the parsed identity, or ErrIdentityZeroed.
func (id *Identity) identity() (age.Identity, error) {
	id.mu.Lock()
	defer id.mu.Unlock()
	if id.parsed == nil {
		return nil, ErrIdentityZeroed
	}
	return id.parsed, nil
}

// recipientOf returns the public recipient secrets are encrypted to, or
// ErrIdentityZeroed.
func (id *Identity) recipientOf() (age.Recipient, error) {
	id.mu.Lock()
	defer id.mu.Unlock()
	if id.parsed == nil {
		return nil, ErrIdentityZeroed
	}
	return id.recipient, nil
}

// Zero destroys the secure buffer and marks the identity as unusable.
// It is safe to call more than once.
func (id *Identity) Zero() {
	id.mu.Lock()
	defer id.mu.Unlock()
	if id.parsed != nil {
		id.buf.Destroy()
		id.parsed = nil
		id.recipient = nil
	}
}

// WrapIdentity encrypts the vault key to passphrase with age's scrypt
// recipient at the given work factor (log2 N; 0 means DefaultWorkFactor).
// The result is what gets stored on disk as vlt.age. Lower work factors are
// for tests only. A factor above MaxWorkFactor is refused, since
// DecryptWithPassphrase would never open the result.
func WrapIdentity(passphrase string, id *Identity, workFactor int) ([]byte, error) {
	if passphrase == "" {
		return nil, fmt.Errorf("crypto.WrapIdentity: %w", errEmptyPassphrase)
	}
	r, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return nil, fmt.Errorf("crypto.WrapIdentity: %w", err)
	}
	if workFactor <= 0 {
		workFactor = DefaultWorkFactor
	}
	if workFactor > MaxWorkFactor {
		return nil, fmt.Errorf("crypto.WrapIdentity: %w (2^%d; at most 2^%d)", ErrWorkFactorTooHigh, workFactor, MaxWorkFactor)
	}
	r.SetWorkFactor(workFactor)

	out, err := wrapTo(r, id)
	if err != nil {
		return nil, fmt.Errorf("crypto.WrapIdentity: %w", err)
	}
	return out, nil
}

// wrapTo encrypts the vault key to r. The recipient's key derivation (for
// scrypt, seconds) runs in age.Encrypt, before the key is needed, so it runs
// without id.mu: Zero (a lock) must not wait for it. Only writing the key
// into the encrypted stream holds the mutex; if the key was zeroed during
// the derivation, the wrap fails and nothing is returned.
func wrapTo(r age.Recipient, id *Identity) ([]byte, error) {
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, r)
	if err != nil {
		return nil, err
	}
	if err := writeKey(w, id); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("close: %w", err)
	}
	return buf.Bytes(), nil
}

// writeKey writes the encoded vault key to w under id.mu, or fails with
// ErrIdentityZeroed. age buffers it and seals it in that buffer when w is
// closed, as for any encryption.
func writeKey(w io.Writer, id *Identity) error {
	id.mu.Lock()
	defer id.mu.Unlock()
	if id.parsed == nil {
		return ErrIdentityZeroed
	}
	if _, err := w.Write(id.buf.Bytes()); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

// UnwrapIdentity decrypts a wrapped vault key with passphrase.
// It returns ErrWrongPassphrase if the passphrase does not match.
func UnwrapIdentity(passphrase string, wrapped []byte) (*Identity, error) {
	plaintext, err := DecryptWithPassphrase(passphrase, wrapped)
	if err != nil {
		return nil, fmt.Errorf("crypto.UnwrapIdentity: %w", err)
	}
	if !IsSecretKey(plaintext) {
		Wipe(plaintext)
		return nil, fmt.Errorf("crypto.UnwrapIdentity: %w", errors.New("wrapped payload is not an age secret key"))
	}
	id, err := ParseIdentity(plaintext)
	if err != nil {
		return nil, fmt.Errorf("crypto.UnwrapIdentity: %w", err)
	}
	return id, nil
}

// WrapIdentityToKey encrypts the vault key id to another vault key, to,
// without a passphrase: whoever holds to can recover id. The store keeps a
// vault's previous key this way after a format upgrade. It runs no key
// derivation.
func WrapIdentityToKey(to, id *Identity) ([]byte, error) {
	r, err := to.recipientOf()
	if err != nil {
		return nil, fmt.Errorf("crypto.WrapIdentityToKey: %w", err)
	}
	out, err := wrapTo(r, id)
	if err != nil {
		return nil, fmt.Errorf("crypto.WrapIdentityToKey: %w", err)
	}
	return out, nil
}

// UnwrapIdentityWithKey decrypts a vault key that WrapIdentityToKey
// encrypted to key.
func UnwrapIdentityWithKey(key *Identity, wrapped []byte) (*Identity, error) {
	plaintext, err := Decrypt(key, wrapped)
	if err != nil {
		return nil, fmt.Errorf("crypto.UnwrapIdentityWithKey: %w", err)
	}
	if !IsSecretKey(plaintext) {
		Wipe(plaintext)
		return nil, fmt.Errorf("crypto.UnwrapIdentityWithKey: %w", errors.New("wrapped payload is not an age secret key"))
	}
	id, err := ParseIdentity(plaintext)
	if err != nil {
		return nil, fmt.Errorf("crypto.UnwrapIdentityWithKey: %w", err)
	}
	return id, nil
}

// IsSecretKey reports whether plaintext looks like an age secret key, hybrid
// post-quantum or X25519, which distinguishes a vault key in vlt.age from a
// legacy sentinel.
func IsSecretKey(plaintext []byte) bool {
	return bytes.HasPrefix(plaintext, []byte(hybridKeyPrefix)) || bytes.HasPrefix(plaintext, []byte(x25519KeyPrefix))
}

// DecryptWithPassphrase decrypts a file that was encrypted directly to a
// passphrase with age's scrypt recipient. Each call runs one scrypt
// derivation, so it is used only for vlt.age and for migrating legacy
// (format 1) vaults. It returns ErrWrongPassphrase if the passphrase does not
// match.
func DecryptWithPassphrase(passphrase string, ciphertext []byte) ([]byte, error) {
	if passphrase == "" {
		return nil, fmt.Errorf("crypto.DecryptWithPassphrase: %w", errEmptyPassphrase)
	}
	if err := checkWorkFactor(ciphertext); err != nil {
		return nil, fmt.Errorf("crypto.DecryptWithPassphrase: %w", err)
	}
	sid, err := age.NewScryptIdentity(passphrase)
	if err != nil {
		return nil, fmt.Errorf("crypto.DecryptWithPassphrase: %w", err)
	}
	// age checks the cap too, but its error has no type; checkWorkFactor
	// says why first, and this stays as a second guard.
	sid.SetMaxWorkFactor(MaxWorkFactor)
	r, err := age.Decrypt(bytes.NewReader(ciphertext), sid)
	if err != nil {
		var noMatch *age.NoIdentityMatchError
		if errors.As(err, &noMatch) {
			return nil, ErrWrongPassphrase
		}
		return nil, fmt.Errorf("crypto.DecryptWithPassphrase: %w", err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("crypto.DecryptWithPassphrase: read: %w", err)
	}
	return out, nil
}

// checkWorkFactor refuses an age file whose scrypt stanza
// ("-> scrypt <salt> <logN>", in the header before the "---" line) asks for
// a work factor above MaxWorkFactor. Anything it can't read is left for age
// to judge.
func checkWorkFactor(ciphertext []byte) error {
	header, _, _ := bytes.Cut(ciphertext, []byte("\n---"))
	for line := range bytes.SplitSeq(header, []byte("\n")) {
		f := bytes.Fields(line)
		if len(f) != 4 || string(f[0]) != "->" || string(f[1]) != "scrypt" {
			continue
		}
		if logN, err := strconv.Atoi(string(f[3])); err == nil && logN > MaxWorkFactor {
			return fmt.Errorf("%w (2^%d; at most 2^%d)", ErrWorkFactorTooHigh, logN, MaxWorkFactor)
		}
	}
	return nil
}

// Wipe overwrites b with zeros. Use it on decrypted plaintext that is no
// longer needed.
func Wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
