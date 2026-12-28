package store

import (
	"bytes"
	"errors"
	"testing"

	"filippo.io/age"

	"github.com/heyjdp/vlt/internal/crypto"
)

// errUnreadable stands, in keySetCase, for a file the key set fails to open
// with neither ErrUpgradeUndone nor errNoRetiredKey: no key it holds is the
// file's recipient.
var errUnreadable = errors.New("no key in the set reads it")

// testKeys are the keys a keySetCase builds its set from: the X25519 key a
// format-2 vault had, and the post-quantum key an upgrade gave it (the
// vault key after the upgrade, and the key copy's key while vlt.age holds
// the X25519 key again).
type testKeys struct {
	old, pq *crypto.Identity
	// onPassphrase is "x" encrypted to a passphrase: a file on neither key.
	onPassphrase []byte
}

// keySetCase is one state of a key set, built with the transitions Open
// makes, and what it answers in that state.
type keySetCase struct {
	name  string
	build func(k testKeys) *keySet
	// openOld and openPQ are what opening a file encrypted to the old key,
	// and one encrypted to the post-quantum key, fails with (nil: it opens).
	openOld, openPQ error
	// save and change are what maySave and mayChangePassphrase return.
	save, change error
	// reason and blockedBy are what undoneStatus returns.
	reason    UndoneReason
	blockedBy string
}

// keySetCases covers every state Open leaves a key set in.
var keySetCases = []keySetCase{
	{
		name:   "format 2, before its upgrade",
		build:  func(k testKeys) *keySet { return &keySet{vault: k.old} },
		openPQ: errUnreadable,
	},
	{
		name:  "new vault, nothing retired",
		build: func(k testKeys) *keySet { return &keySet{vault: k.pq} },
		// An X25519 file in a post-quantum vault needs the retired key.
		openOld: errNoRetiredKey,
	},
	{
		name: "upgraded, retired key kept",
		build: func(k testKeys) *keySet {
			ks := &keySet{vault: k.pq}
			ks.holdRetired(k.old)
			return ks
		},
	},
	{
		name: "upgrade just committed",
		build: func(k testKeys) *keySet {
			ks := &keySet{vault: k.old}
			ks.upgradeTo(k.pq)
			return ks
		},
	},
	{
		name: "undone, key copy under another passphrase",
		build: func(k testKeys) *keySet {
			ks := &keySet{vault: k.old}
			ks.markUndone(UndoneOtherPassphrase, "")
			return ks
		},
		openPQ: ErrUpgradeUndone,
		// Saves go to the X25519 key vlt.age holds, which every copy reads.
		change: ErrUpgradeUndone,
		reason: UndoneOtherPassphrase,
	},
	{
		name: "key copy held, its retired key unreadable for now",
		build: func(k testKeys) *keySet {
			ks := &keySet{vault: k.old}
			ks.holdKeyCopy(k.pq)
			return ks
		},
	},
	{
		name: "key copy held, to be put back",
		build: func(k testKeys) *keySet {
			ks := &keySet{vault: k.old}
			ks.holdKeyCopy(k.pq)
			ks.planRestore([]byte("key copy"), false)
			return ks
		},
		change: errRestorePending,
	},
	{
		name: "key copy held, to be put back with its retired key kept again",
		build: func(k testKeys) *keySet {
			ks := &keySet{vault: k.old}
			ks.holdKeyCopy(k.pq)
			ks.planRestore([]byte("key copy"), true)
			return ks
		},
		change: errRestorePending,
	},
	{
		name: "key copy held, vlt.age holding another X25519 key",
		build: func(k testKeys) *keySet {
			ks := &keySet{vault: k.old}
			ks.holdKeyCopy(k.pq)
			ks.markUndone(UndoneOtherKey, "")
			return ks
		},
		change: ErrUpgradeUndone,
		reason: UndoneOtherKey,
	},
	{
		name: "opened through the key copy, retired key lost",
		build: func(k testKeys) *keySet {
			ks := &keySet{vault: k.pq}
			ks.markUndone(UndoneNoRetiredKey, "")
			return ks
		},
		openOld: ErrUpgradeUndone,
		// vlt.age is the only file left holding the old key.
		save:   ErrUpgradeUndone,
		change: ErrUpgradeUndone,
		reason: UndoneNoRetiredKey,
	},
	{
		name: "opened through the key copy, old key assumed",
		build: func(k testKeys) *keySet {
			ks := &keySet{vault: k.pq}
			ks.assumeOldKey(k.old, []byte("key copy"))
			return ks
		},
		save:   errRestorePending,
		change: errRestorePending,
	},
	{
		name: "opened through the key copy, a secret blocking the restore",
		build: func(k testKeys) *keySet {
			ks := &keySet{vault: k.pq}
			ks.assumeOldKey(k.old, []byte("key copy"))
			ks.markUndone(UndoneOtherKey, "work/stray.age")
			return ks
		},
		save:      errRestorePending,
		change:    ErrUpgradeUndone,
		reason:    UndoneOtherKey,
		blockedBy: "work/stray.age",
	},
	{
		name: "key copy put back",
		build: func(k testKeys) *keySet {
			ks := &keySet{vault: k.old}
			ks.holdKeyCopy(k.pq)
			ks.planRestore([]byte("key copy"), false)
			ks.restored()
			return ks
		},
	},
	{
		name: "key copy put back after opening through it",
		build: func(k testKeys) *keySet {
			ks := &keySet{vault: k.pq}
			ks.assumeOldKey(k.old, []byte("key copy"))
			ks.restored()
			return ks
		},
	},
}

// newTestKeys returns a fresh X25519 key and post-quantum key, zeroed when
// the test ends.
func newTestKeys(t *testing.T) testKeys {
	t.Helper()
	pq, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	k := testKeys{old: legacyVaultKey(t), pq: pq, onPassphrase: encryptToPassphrase(t)}
	t.Cleanup(func() { k.old.Zero(); k.pq.Zero() })
	return k
}

// encryptToPassphrase returns "x" encrypted to a passphrase (work factor
// 10, which the key set never derives: it holds no passphrase).
func encryptToPassphrase(t *testing.T) []byte {
	t.Helper()
	r, err := age.NewScryptRecipient(internalPass)
	if err != nil {
		t.Fatal(err)
	}
	r.SetWorkFactor(10)
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// encryptTo returns "x" encrypted to key.
func encryptTo(t *testing.T, key *crypto.Identity) []byte {
	t.Helper()
	ciphertext, err := crypto.Encrypt(key, []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	return ciphertext
}

// checkOpen fails t unless opening ciphertext gives want: "x" for nil,
// some error other than the store's sentinels for errUnreadable, and that
// sentinel otherwise.
func checkOpen(t *testing.T, what string, ks *keySet, ciphertext []byte, want error) {
	t.Helper()
	got, err := ks.open(ciphertext)
	switch {
	case want == nil:
		if err != nil || string(got) != "x" {
			t.Errorf("open(%s) = %q, %v; want it read", what, got, err)
		}
	case errors.Is(want, errUnreadable):
		if err == nil || errors.Is(err, ErrUpgradeUndone) || errors.Is(err, errNoRetiredKey) {
			t.Errorf("open(%s) = %v; want it unreadable to every key in the set", what, err)
		}
	case !errors.Is(err, want):
		t.Errorf("open(%s) = %v; want %v", what, err, want)
	}
}

// In each state Open leaves it in, the key set opens the files it holds a
// key for and refuses the rest with the error that says why, and refuses
// saves and passphrase changes exactly as the Store did with its flags.
func TestKeySet_AnswersWhatEachStateAllows(t *testing.T) {
	t.Parallel()
	for _, tc := range keySetCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			k := newTestKeys(t)
			ks := tc.build(k)

			checkOpen(t, "a file on the old key", ks, encryptTo(t, k.old), tc.openOld)
			checkOpen(t, "a file on the post-quantum key", ks, encryptTo(t, k.pq), tc.openPQ)
			// Neither kind of key: never sent to the retired key or reported as
			// an undone upgrade, in any state. (Mutant: open testing !PostQuantum
			// for the retired key's branch.)
			checkOpen(t, "a file on a passphrase", ks, k.onPassphrase, errUnreadable)
			checkOpen(t, "a file that isn't age", ks, []byte("not an age file\n"), errUnreadable)
			if err := ks.maySave(); !errors.Is(err, tc.save) {
				t.Errorf("maySave() = %v; want %v", err, tc.save)
			}
			if err := ks.mayChangePassphrase(); !errors.Is(err, tc.change) {
				t.Errorf("mayChangePassphrase() = %v; want %v", err, tc.change)
			}
			if reason, by := ks.undoneStatus(); reason != tc.reason || by != tc.blockedBy {
				t.Errorf("undoneStatus() = %v, %q; want %v, %q", reason, by, tc.reason, tc.blockedBy)
			}
		})
	}
}

// What the key set encrypts, the files it reads open: a save goes to the
// vault key, which is the old key while vlt.age holds it and the
// post-quantum key once it is put back.
func TestKeySet_EncryptsToTheVaultKey(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		build  func(k testKeys) *keySet
		wantPQ bool
	}{
		{"format 2", func(k testKeys) *keySet { return &keySet{vault: k.old} }, false},
		{"key copy held", func(k testKeys) *keySet {
			ks := &keySet{vault: k.old}
			ks.holdKeyCopy(k.pq)
			return ks
		}, false},
		{"upgrade just committed", func(k testKeys) *keySet {
			ks := &keySet{vault: k.old}
			ks.upgradeTo(k.pq)
			return ks
		}, true},
		{"key copy put back", func(k testKeys) *keySet {
			ks := &keySet{vault: k.pq}
			ks.assumeOldKey(k.old, []byte("key copy"))
			ks.restored()
			return ks
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			k := newTestKeys(t)
			ks := tc.build(k)
			ciphertext, err := ks.encrypt([]byte("x"))
			if err != nil {
				t.Fatalf("encrypt: %v", err)
			}
			if got := crypto.RecipientsOf(ciphertext).PostQuantum; got != tc.wantPQ || ks.postQuantum() != tc.wantPQ {
				t.Errorf("encrypted to a post-quantum key %v, postQuantum() %v; want %v", got, ks.postQuantum(), tc.wantPQ)
			}
			wantKey := k.old
			if tc.wantPQ {
				wantKey = k.pq
			}
			if got, err := crypto.Decrypt(wantKey, ciphertext); err != nil || string(got) != "x" {
				t.Errorf("Decrypt with the expected vault key = %q, %v", got, err)
			}
		})
	}
}

// Putting the key copy back hands over the key it wrote back to vlt.age,
// moves the key copy's key to the vault key and the X25519 key to the
// retired key, and leaves nothing more to restore.
func TestKeySet_RestoredHandsOverTheKeyCopyAndSwapsTheKeys(t *testing.T) {
	t.Parallel()
	k := newTestKeys(t)
	ks := &keySet{vault: k.pq}
	ks.assumeOldKey(k.old, []byte("key copy"))

	wrapped := ks.restored()

	if string(wrapped) != "key copy" {
		t.Errorf("restored() = %q; want the key copy", wrapped)
	}
	if ks.vault != k.pq || ks.retired != k.old || ks.holdsKeyCopy() {
		t.Errorf("after restored(): vault is the post-quantum key %v, retired the old key %v, key copy's key held %v; want true, true, false",
			ks.vault == k.pq, ks.retired == k.old, ks.holdsKeyCopy())
	}
	if ks.restorePending() || ks.oldKeyUnverified {
		t.Errorf("after restored(): restore pending %v, old key unverified %v; want neither", ks.restorePending(), ks.oldKeyUnverified)
	}
}

// zero zeroes every key the set holds, so a locked Store reads nothing.
func TestKeySet_ZeroZeroesEveryKey(t *testing.T) {
	t.Parallel()
	k := newTestKeys(t)
	spare, err := crypto.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	ks := &keySet{vault: k.old, retired: spare, pqKey: k.pq}

	ks.zero()

	for name, key := range map[string]*crypto.Identity{"vault": k.old, "retired": spare, "key copy's": k.pq} {
		if _, err := key.PublicKey(); !errors.Is(err, crypto.ErrIdentityZeroed) {
			t.Errorf("the %s key after zero: %v; want ErrIdentityZeroed", name, err)
		}
	}
}
