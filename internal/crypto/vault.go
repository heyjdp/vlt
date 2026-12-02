package crypto

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"filippo.io/age"
)

// Encrypt encrypts plaintext to the vault key's recipient: hybrid ML-KEM-768
// + X25519 for a post-quantum key, X25519 for a legacy one. It runs no key
// derivation, so it is cheap enough to call per secret.
func Encrypt(id *Identity, plaintext []byte) ([]byte, error) {
	recipient, err := id.recipientOf()
	if err != nil {
		return nil, fmt.Errorf("crypto.Encrypt: %w", err)
	}
	out, err := encryptTo(recipient, plaintext)
	if err != nil {
		return nil, fmt.Errorf("crypto.Encrypt: %w", err)
	}
	return out, nil
}

// Decrypt decrypts ciphertext that was encrypted to the vault key.
func Decrypt(id *Identity, ciphertext []byte) ([]byte, error) {
	identity, err := id.identity()
	if err != nil {
		return nil, fmt.Errorf("crypto.Decrypt: %w", err)
	}

	r, err := age.Decrypt(bytes.NewReader(ciphertext), identity)
	if err != nil {
		return nil, fmt.Errorf("crypto.Decrypt: %w", err)
	}

	plaintext, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("crypto.Decrypt: read: %w", err)
	}

	return plaintext, nil
}

// encryptTo encrypts plaintext to a single age recipient.
func encryptTo(r age.Recipient, plaintext []byte) ([]byte, error) {
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, r)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(plaintext); err != nil {
		return nil, fmt.Errorf("write: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("close: %w", err)
	}
	return buf.Bytes(), nil
}

// ErrNotRecipient is returned by Unwraps for a file whose header holds the
// file key for other recipients only.
var ErrNotRecipient = errors.New("not a recipient of the file")

// Unwraps reports, as a nil error, whether id is a recipient of the age
// file ciphertext: whether it unwraps the file key in its header. It
// returns ErrNotRecipient if the header has no stanza id unwraps, and
// another error for a file it can't tell about (a damaged header, or one
// cut short before the body's nonce). The rest of the body is not read, so
// a file damaged after that passes.
func Unwraps(id *Identity, ciphertext []byte) error {
	identity, err := id.identity()
	if err != nil {
		return fmt.Errorf("crypto.Unwraps: %w", err)
	}
	_, err = age.Decrypt(bytes.NewReader(ciphertext), identity)
	var noMatch *age.NoIdentityMatchError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &noMatch):
		return fmt.Errorf("crypto.Unwraps: %w: %w", ErrNotRecipient, err)
	default:
		return fmt.Errorf("crypto.Unwraps: %w", err)
	}
}
