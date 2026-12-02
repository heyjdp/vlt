package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/heyjdp/vlt/internal/crypto"
)

// r5LostReply writes name, then fails as if the server's reply to the
// rename was lost: the file holds the new contents, and the error says the
// write is uncertain.
type r5LostReply struct {
	vaultFS
	name string
}

func (f r5LostReply) WriteFileAtomic(name string, data []byte) error {
	if err := f.vaultFS.WriteFileAtomic(name, data); err != nil || name != f.name {
		return err
	}
	return mayHaveWritten(errors.New("injected: reply lost after writing " + name))
}

// r5Refuses refuses every atomic write of name, after the first allow.
type r5Refuses struct {
	vaultFS
	name   string
	allow  int
	writes *int
}

func (f r5Refuses) WriteFileAtomic(name string, data []byte) error {
	if name == f.name {
		*f.writes++
		if *f.writes > f.allow {
			return errors.New("injected: cannot write " + name)
		}
	}
	return f.vaultFS.WriteFileAtomic(name, data)
}

// r5UnreadableKeyCopy fails every read of vlt.keycopy.age with an
// error other than fs.ErrNotExist.
type r5UnreadableKeyCopy struct{ vaultFS }

func (f r5UnreadableKeyCopy) ReadFile(name string) ([]byte, error) {
	if name == keyCopyFile {
		return nil, errors.New("injected: permission denied")
	}
	return f.vaultFS.ReadFile(name)
}

// A key swap whose reply was lost may have landed under the new passphrase,
// so vlt.keycopy.age stays under it too: put back under the old one, it
// would let the old passphrase undo the change (openKeyCopy).
func TestChangePassphrase_AnUncertainKeySwapNeverLetsTheOldPassphraseUndoIt(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return r5LostReply{vaultFS: f, name: keyFile} }))
	err := s.ChangePassphrase(context.Background(), internalPass, "new-passphrase")
	if ChangeOf(err) != MaybeChanged {
		t.Fatalf("ChangePassphrase = %v; want it reported maybe changed", err)
	}
	s.Close()
	<-s.Closed()

	if _, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10)); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("Open with the passphrase from before the change = %v; want ErrWrongPassphrase", err)
	}
	again, err := Open(context.Background(), dir, "new-passphrase", quiet(), WithWorkFactor(10))
	if err != nil {
		t.Fatalf("the new passphrase must open the vault: %v", err)
	}
	defer again.Close()
	assertReadable(t, again, "a", "b", "c")
}

// An uncertain write of vlt.keycopy.age refuses the change as maybe
// made, leaving vlt.age as it was and the key copy in place, rather
// than removing it as one that couldn't be written.
func TestChangePassphrase_AnUncertainMoveOfTheKeyCopyKeepsIt(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	keyBefore := fileBytes(t, filepath.Join(dir, keyFile))
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS { return r5LostReply{vaultFS: f, name: keyCopyFile} }))
	err := s.ChangePassphrase(context.Background(), internalPass, "new-passphrase")
	if ChangeOf(err) != MaybeChanged {
		t.Fatalf("ChangePassphrase = %v; want it reported maybe changed", err)
	}
	s.Close()
	<-s.Closed()

	if !bytes.Equal(keyBefore, fileBytes(t, filepath.Join(dir, keyFile))) {
		t.Error("vlt.age was replaced after the move of the key copy was uncertain")
	}
	if !exists(t, filepath.Join(dir, keyCopyFile)) {
		t.Errorf("%s was removed: the way back from an older copy's write is lost", keyCopyFile)
	}
}

// When vlt.age can't be replaced and vlt.keycopy.age, already moved,
// can't be put back, the change is maybe made: the new passphrase opens
// that file, and the next unlock with it finishes the change.
func TestChangePassphrase_AKeyCopyThatCantBePutBackMakesTheChangeUncertain(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	writes := 0
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return keySwapFails{r5Refuses{vaultFS: f, name: keyCopyFile, allow: 1, writes: &writes}}
	}))
	err := s.ChangePassphrase(context.Background(), internalPass, "new-passphrase")
	if ChangeOf(err) != MaybeChanged {
		t.Fatalf("ChangePassphrase = %v; want it reported maybe changed", err)
	}
	s.Close()
	<-s.Closed()

	again, err := Open(context.Background(), dir, "new-passphrase", quiet(), WithWorkFactor(10))
	if err != nil {
		t.Fatalf("the new passphrase must open the vault: %v", err)
	}
	defer again.Close()
	assertReadable(t, again, "a", "b", "c")
}

// A vault created post-quantum has no vlt.keycopy.age, and a passphrase
// change must not create one.
func TestChangePassphrase_OnAVaultWithoutAKeyCopyWritesNone(t *testing.T) {
	t.Parallel()
	dir := closedVault(t)
	if exists(t, filepath.Join(dir, keyCopyFile)) {
		t.Fatalf("setup: a new vault has %s", keyCopyFile)
	}
	s := openAt(t, dir)
	if err := s.ChangePassphrase(context.Background(), internalPass, "new-passphrase"); err != nil {
		t.Fatal(err)
	}
	if exists(t, filepath.Join(dir, keyCopyFile)) {
		t.Errorf("a passphrase change on a vault without one wrote %s", keyCopyFile)
	}
}

// An undone upgrade whose lost vlt.retired.age can't be written again is
// not put back: vlt.age keeps the X25519 key, so copies holding it, and
// this one, still read every secret.
func TestOpen_DoesntPutBackAnUpgradeWhoseLostRetiredKeyCantBeWrittenAgain(t *testing.T) {
	t.Parallel()
	dir, oldKey := upgradedVault(t)
	revert(t, dir, oldKey, internalPass, true)
	writeSecretsTo(t, dir, oldKey, "d")
	if err := os.Remove(filepath.Join(dir, retiredFile)); err != nil {
		t.Fatal(err)
	}
	keyBefore := fileBytes(t, filepath.Join(dir, keyFile))

	writes := 0
	s := openAt(t, dir, withFS(func(f vaultFS) vaultFS {
		return r5Refuses{vaultFS: f, name: retiredFile, writes: &writes}
	}))
	assertReadable(t, s, "a", "b", "c", "d")
	if !bytes.Equal(keyBefore, fileBytes(t, filepath.Join(dir, keyFile))) {
		t.Error("vlt.age was given the post-quantum key with no vlt.retired.age to read the old key's secrets")
	}
	key, err := crypto.UnwrapIdentity(internalPass, fileBytes(t, filepath.Join(dir, keyFile)))
	if err != nil {
		t.Fatal(err)
	}
	defer key.Zero()
	if key.PostQuantum() {
		t.Error("vlt.age holds the post-quantum key")
	}
}

// An unreadable vlt.keycopy.age doesn't stop the unlock, and isn't taken
// for one that is gone.
func TestOpen_AnUnreadableKeyCopyStillUnlocksAndIsKept(t *testing.T) {
	t.Parallel()
	dir, _ := upgradedVault(t)
	s, err := Open(context.Background(), dir, internalPass, quiet(), WithWorkFactor(10),
		withFS(func(f vaultFS) vaultFS { return r5UnreadableKeyCopy{f} }))
	if err != nil {
		t.Fatalf("Open with %s unreadable = %v; want it unlocked", keyCopyFile, err)
	}
	t.Cleanup(s.Close)
	assertReadable(t, s, "a", "b", "c")
	s.Close()
	<-s.Closed()
	if !exists(t, filepath.Join(dir, keyCopyFile)) {
		t.Errorf("an unlock that couldn't read %s removed it", keyCopyFile)
	}
}
