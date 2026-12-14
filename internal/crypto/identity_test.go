package crypto_test

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/heyjdp/vlt/internal/crypto"
)

func newID(t *testing.T) *crypto.Identity {
	t.Helper()
	id, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatalf("GenerateIdentity: %v", err)
	}
	t.Cleanup(id.Zero)
	return id
}

func TestGenerateIdentity_ReturnsAPostQuantumKey(t *testing.T) {
	t.Parallel()

	id := newID(t)
	pub, err := id.PublicKey()
	if err != nil {
		t.Fatalf("PublicKey: %v", err)
	}
	if !strings.HasPrefix(pub, "age1pq1") {
		t.Fatalf("public key %q is not a post-quantum (age1pq1) key", pub)
	}
	if !id.PostQuantum() {
		t.Fatal("a generated vault key must be post-quantum")
	}
}

// legacyKey returns an X25519 secret key, as vlt 0.1 to 0.3 generated.
func legacyKey(t *testing.T) *age.X25519Identity {
	t.Helper()
	x, err := age.GenerateX25519Identity() //nolint:staticcheck // vlt still reads vaults made with X25519 keys, so tests make them
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func TestParseIdentity_AcceptsALegacyX25519Key(t *testing.T) {
	t.Parallel()

	x := legacyKey(t)
	id, err := crypto.ParseIdentity([]byte(x.String()))
	if err != nil {
		t.Fatalf("ParseIdentity: %v", err)
	}
	defer id.Zero()
	if id.PostQuantum() {
		t.Fatal("an X25519 key is not post-quantum")
	}
	if pub, err := id.PublicKey(); err != nil || pub != x.Recipient().String() {
		t.Fatalf("PublicKey = %q, %v; want %q", pub, err, x.Recipient().String())
	}
	ciphertext, err := crypto.Encrypt(id, []byte("x"))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if !bytes.Contains(ciphertext, []byte("\n-> X25519 ")) {
		t.Fatal("a legacy key encrypts to its X25519 recipient")
	}
	if got, err := crypto.Decrypt(id, ciphertext); err != nil || string(got) != "x" {
		t.Fatalf("Decrypt = %q, %v", got, err)
	}
}

func TestParseIdentity_AcceptsAPostQuantumKey(t *testing.T) {
	t.Parallel()

	h, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	id, err := crypto.ParseIdentity([]byte(h.String()))
	if err != nil {
		t.Fatalf("ParseIdentity: %v", err)
	}
	defer id.Zero()
	if !id.PostQuantum() {
		t.Fatal("an AGE-SECRET-KEY-PQ-1 key is post-quantum")
	}
	if pub, err := id.PublicKey(); err != nil || pub != h.Recipient().String() {
		t.Fatalf("PublicKey = %q, %v; want %q", pub, err, h.Recipient().String())
	}
}

func TestDecrypt_AKeyCannotReadTheOtherKindsFiles(t *testing.T) {
	t.Parallel()

	legacy, err := crypto.ParseIdentity([]byte(legacyKey(t).String()))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Zero()
	pq := newID(t)

	toLegacy, err := crypto.Encrypt(legacy, []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	toPQ, err := crypto.Encrypt(pq, []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crypto.Decrypt(pq, toLegacy); err == nil {
		t.Fatal("the post-quantum key read a file encrypted to the legacy key")
	}
	if _, err := crypto.Decrypt(legacy, toPQ); err == nil {
		t.Fatal("the legacy key read a file encrypted to the post-quantum key")
	}
}

func TestGenerateIdentity_KeysAreUnique(t *testing.T) {
	t.Parallel()

	a, err := newID(t).PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	b, err := newID(t).PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("two generated keys share a recipient")
	}
}

func TestIdentity_Zero_IsIdempotent(t *testing.T) {
	t.Parallel()

	id := newID(t)
	id.Zero()
	id.Zero()
	if _, err := id.PublicKey(); !errors.Is(err, crypto.ErrIdentityZeroed) {
		t.Fatalf("expected ErrIdentityZeroed after Zero, got %v", err)
	}
}

func TestIdentity_PublicKey_FailsAfterZero(t *testing.T) {
	t.Parallel()

	id := newID(t)
	id.Zero()
	if _, err := id.PublicKey(); !errors.Is(err, crypto.ErrIdentityZeroed) {
		t.Fatalf("expected ErrIdentityZeroed, got %v", err)
	}
}

func TestWrapUnwrap_RoundTrip(t *testing.T) {
	t.Parallel()

	legacy, err := crypto.ParseIdentity([]byte(legacyKey(t).String()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(legacy.Zero)
	for name, id := range map[string]*crypto.Identity{"post-quantum": newID(t), "legacy X25519": legacy} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			wrapped, err := crypto.WrapIdentity("correct-horse", id, 10)
			if err != nil {
				t.Fatalf("WrapIdentity: %v", err)
			}

			got, err := crypto.UnwrapIdentity("correct-horse", wrapped)
			if err != nil {
				t.Fatalf("UnwrapIdentity: %v", err)
			}
			defer got.Zero()

			want, _ := id.PublicKey()
			have, _ := got.PublicKey()
			if want != have || got.PostQuantum() != id.PostQuantum() {
				t.Fatal("unwrapped key differs from the original")
			}
		})
	}
}

func TestUnwrapIdentity_FailsWithWrongPassphrase(t *testing.T) {
	t.Parallel()

	wrapped, err := crypto.WrapIdentity("correct-horse", newID(t), 10)
	if err != nil {
		t.Fatalf("WrapIdentity: %v", err)
	}
	if _, err := crypto.UnwrapIdentity("wrong-horse", wrapped); !errors.Is(err, crypto.ErrWrongPassphrase) {
		t.Fatalf("expected ErrWrongPassphrase, got %v", err)
	}
}

func TestUnwrapIdentity_RejectsNonKeyPayload(t *testing.T) {
	t.Parallel()

	// A legacy format-1 sentinel decrypts fine but is not a key.
	r, err := age.NewScryptRecipient("pw")
	if err != nil {
		t.Fatal(err)
	}
	r.SetWorkFactor(10)
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("unlocked")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	_, err = crypto.UnwrapIdentity("pw", buf.Bytes())
	if err == nil || errors.Is(err, crypto.ErrWrongPassphrase) {
		t.Fatalf("expected a not-a-key error, got %v", err)
	}
}

func TestWrapIdentity_RejectsEmptyPassphrase(t *testing.T) {
	t.Parallel()

	if _, err := crypto.WrapIdentity("", newID(t), 10); err == nil {
		t.Fatal("expected error for empty passphrase")
	}
}

func TestWrapIdentity_FailsAfterZero(t *testing.T) {
	t.Parallel()

	id := newID(t)
	id.Zero()
	if _, err := crypto.WrapIdentity("pw", id, 10); !errors.Is(err, crypto.ErrIdentityZeroed) {
		t.Fatalf("expected ErrIdentityZeroed, got %v", err)
	}
}

func TestParseIdentity_RejectsGarbage(t *testing.T) {
	t.Parallel()

	if _, err := crypto.ParseIdentity([]byte("AGE-SECRET-KEY-1NOTAKEY")); err == nil {
		t.Fatal("expected parse error")
	}
}

func TestIsSecretKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  bool
	}{
		{"secret key", "AGE-SECRET-KEY-1QQQ", true},
		{"post-quantum secret key", "AGE-SECRET-KEY-PQ-1QQQ", true},
		{"plugin key", "AGE-PLUGIN-YUBIKEY-1QQQ", false},
		{"legacy sentinel", "unlocked", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := crypto.IsSecretKey([]byte(tt.input)); got != tt.want {
				t.Fatalf("IsSecretKey(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

// withWorkFactor rewrites the work factor in an scrypt file's header, as
// whoever can write vlt.age could. The header's MAC no longer matches, but
// the work factor must be refused before any key derivation runs.
func withWorkFactor(t *testing.T, file []byte, logN int) []byte {
	t.Helper()
	lines := strings.Split(string(file), "\n")
	for i, line := range lines {
		if f := strings.Fields(line); len(f) == 4 && f[0] == "->" && f[1] == "scrypt" {
			f[3] = strconv.Itoa(logN)
			lines[i] = strings.Join(f, " ")
			return []byte(strings.Join(lines, "\n"))
		}
	}
	t.Fatal("no scrypt stanza in the file")
	return nil
}

func TestDecryptWithPassphrase_RefusesAWorkFactorAboveTheCap(t *testing.T) {
	t.Parallel()

	r, err := age.NewScryptRecipient("right-pass")
	if err != nil {
		t.Fatal(err)
	}
	r.SetWorkFactor(10)
	good, err := encryptToRecipient(r, []byte("key"))
	if err != nil {
		t.Fatal(err)
	}
	for _, logN := range []int{crypto.MaxWorkFactor + 1, 22, 30} {
		start := time.Now()
		_, err := crypto.DecryptWithPassphrase("right-pass", withWorkFactor(t, good, logN))
		if !errors.Is(err, crypto.ErrWorkFactorTooHigh) {
			t.Errorf("work factor %d: err = %v; want ErrWorkFactorTooHigh", logN, err)
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("work factor %d: refusing took %v; no key derivation should run", logN, d)
		}
	}
}

func TestMaxWorkFactor_IsNotBelowTheDefault(t *testing.T) {
	t.Parallel()
	if crypto.MaxWorkFactor < crypto.DefaultWorkFactor {
		t.Fatalf("MaxWorkFactor %d is below DefaultWorkFactor %d: vlt couldn't open its own vaults",
			crypto.MaxWorkFactor, crypto.DefaultWorkFactor)
	}
}

func TestWrapIdentityToKey_RoundTripsALegacyKeyUnderAPostQuantumOne(t *testing.T) {
	t.Parallel()

	legacy, err := crypto.ParseIdentity([]byte(legacyKey(t).String()))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Zero()
	pq := newID(t)

	wrapped, err := crypto.WrapIdentityToKey(pq, legacy)
	if err != nil {
		t.Fatalf("WrapIdentityToKey: %v", err)
	}
	header, _, _ := bytes.Cut(wrapped, []byte("\n---"))
	if !bytes.Contains(header, []byte("\n-> mlkem768x25519 ")) || bytes.Contains(header, []byte("\n-> X25519 ")) {
		t.Fatalf("the kept key should be encrypted to the post-quantum key only:\n%s", header)
	}
	if bytes.Contains(wrapped, []byte("AGE-SECRET-KEY")) {
		t.Fatal("the wrapped key is in the clear")
	}

	got, err := crypto.UnwrapIdentityWithKey(pq, wrapped)
	if err != nil {
		t.Fatalf("UnwrapIdentityWithKey: %v", err)
	}
	defer got.Zero()
	if mustPub(t, got) != mustPub(t, legacy) || got.PostQuantum() {
		t.Fatal("unwrapped key differs from the original")
	}
	if _, err := crypto.UnwrapIdentityWithKey(newID(t), wrapped); err == nil {
		t.Fatal("another key unwrapped it")
	}
}

func TestUnwrapIdentityWithKey_RefusesAFileThatHoldsNoKey(t *testing.T) {
	t.Parallel()

	pq := newID(t)
	notAKey, err := crypto.Encrypt(pq, []byte(`{"name":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crypto.UnwrapIdentityWithKey(pq, notAKey); err == nil {
		t.Fatal("a secret was taken for a key")
	}
}

func mustPub(t *testing.T, id *crypto.Identity) string {
	t.Helper()
	pub, err := id.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	return pub
}
