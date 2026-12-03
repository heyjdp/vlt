package crypto_test

import (
	"errors"
	"testing"

	"github.com/heyjdp/vlt/internal/crypto"
)

// A zeroed identity is no file's recipient: Unwraps reports
// ErrIdentityZeroed, never nil, as Encrypt and Decrypt do: a nil would
// count the file as one the key unwraps. (Killed mutant: returning nil when the identity is zeroed.)
func TestUnwraps_FailsWithZeroedIdentity(t *testing.T) {
	t.Parallel()

	id := newID(t)
	ciphertext, err := crypto.Encrypt(id, []byte("x"))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	id.Zero()
	if err := crypto.Unwraps(id, ciphertext); !errors.Is(err, crypto.ErrIdentityZeroed) {
		t.Fatalf("Unwraps after Zero = %v; want ErrIdentityZeroed", err)
	}
}

// Bytes that aren't an age file have no recipient: Unwraps fails on them.
func TestUnwraps_FailsOnNonAgeData(t *testing.T) {
	t.Parallel()

	id := newID(t)
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"not age", []byte("plain text, not an age file\n")},
		{"header cut short", []byte("age-encryption.org/v1\n-> X25519 ")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := crypto.Unwraps(id, tc.data); err == nil {
				t.Errorf("Unwraps(%q) = nil; want an error", tc.data)
			}
		})
	}
}
