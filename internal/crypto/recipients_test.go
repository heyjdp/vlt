package crypto_test

import (
	"testing"

	"github.com/heyjdp/vlt/internal/crypto"
)

// RecipientsOf names the kind of key each real file is encrypted to: a
// post-quantum vault key, a legacy X25519 one, or a passphrase.
func TestRecipientsOf_NamesTheKindOfKeyAFileIsEncryptedTo(t *testing.T) {
	t.Parallel()

	legacy, err := crypto.ParseIdentity([]byte(legacyKey(t).String()))
	if err != nil {
		t.Fatalf("ParseIdentity: %v", err)
	}
	defer legacy.Zero()
	pq := newID(t)
	toPQ, err := crypto.Encrypt(pq, []byte("x"))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	toLegacy, err := crypto.Encrypt(legacy, []byte("x"))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	toPassphrase, err := crypto.WrapIdentity("correct-horse", pq, 10)
	if err != nil {
		t.Fatalf("WrapIdentity: %v", err)
	}

	for _, tc := range []struct {
		name string
		data []byte
		want crypto.Recipients
	}{
		{"post-quantum key", toPQ, crypto.Recipients{PostQuantum: true}},
		{"legacy X25519 key", toLegacy, crypto.Recipients{X25519: true}},
		{"passphrase", toPassphrase, crypto.Recipients{Passphrase: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := crypto.RecipientsOf(tc.data); got != tc.want {
				t.Errorf("RecipientsOf = %+v; want %+v", got, tc.want)
			}
		})
	}
}

// RecipientsOf reads only the header's stanza lines: a stanza name in the
// body, a line that only starts like one, or bytes that aren't an age file
// count for nothing, and a header with several stanzas reports each.
func TestRecipientsOf_ReadsOnlyTheHeadersStanzaLines(t *testing.T) {
	t.Parallel()

	const intro = "age-encryption.org/v1\n"
	for _, tc := range []struct {
		name string
		data string
		want crypto.Recipients
	}{
		{"empty", "", crypto.Recipients{}},
		{"not age", "plain text, not an age file\n", crypto.Recipients{}},
		{"several stanzas", intro + "-> X25519 a\nb\n-> mlkem768x25519 c\nd\n-> scrypt e 18\nf\n--- mac\n", crypto.Recipients{X25519: true, PostQuantum: true, Passphrase: true}},
		{"stanza name in the body", intro + "-> X25519 a\nb\n--- mac\n\n-> scrypt e 18\n", crypto.Recipients{X25519: true}},
		{"name without its argument", intro + "-> X25519\n--- mac\n", crypto.Recipients{}},
		{"stanza text mid-line", intro + "-> scrypt e 18 -> X25519 a\nf\n--- mac\n", crypto.Recipients{Passphrase: true}},
		{"longer name", intro + "-> X25519x a\n--- mac\n", crypto.Recipients{}},
		{"header cut short", intro + "-> mlkem768x25519 ", crypto.Recipients{PostQuantum: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := crypto.RecipientsOf([]byte(tc.data)); got != tc.want {
				t.Errorf("RecipientsOf(%q) = %+v; want %+v", tc.data, got, tc.want)
			}
		})
	}
}
