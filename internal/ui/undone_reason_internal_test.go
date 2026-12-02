package ui

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"

	"github.com/heyjdp/vlt/internal/crypto"
	"github.com/heyjdp/vlt/internal/store"
)

// x25519Key wraps a new X25519 key to passphrase, as vlt 0.4 and
// older copies write vlt.age.
func x25519Key(t *testing.T, passphrase string) []byte {
	t.Helper()
	x, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	id, err := crypto.ParseIdentity([]byte(x.String()))
	if err != nil {
		t.Fatal(err)
	}
	defer id.Zero()
	wrapped, err := crypto.WrapIdentity(passphrase, id, 10)
	if err != nil {
		t.Fatal(err)
	}
	return wrapped
}

// A format-2 vault is upgraded; then an older copy (finishing a format-1
// migration across two unlocks, which the design allows) puts another
// X25519 key in vlt.age, under the same passphrase. The unlock reports the
// upgrade undone because vlt.age holds another key (UndoneOtherKey), and
// the dialog says so, without telling the user to restore a
// vlt.retired.age that is there.
func TestUpgradeUndoneMessage_SaysVltAgeHoldsAnotherKeyWhenTheRetiredKeyIsPresent(t *testing.T) {
	t.Parallel()
	const pass = "review9-passphrase"
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("vlt.age", x25519Key(t, pass))
	write("vlt.json", []byte(`{"format":2}`+"\n"))
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))

	s, err := store.Open(context.Background(), dir, pass, quiet, store.WithWorkFactor(10))
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	<-s.Closed()
	if _, err := os.Stat(filepath.Join(dir, "vlt.keycopy.age")); err != nil {
		t.Fatalf("setup: the vault wasn't upgraded: %v", err)
	}
	write("vlt.age", x25519Key(t, pass))

	s, err = store.Open(context.Background(), dir, pass, quiet, store.WithWorkFactor(10))
	if err != nil {
		t.Fatal(err)
	}
	undone, why, blocked := s.UpgradeUndone(), s.UpgradeUndoneReason(), s.UpgradeBlockedBy()
	s.Close()
	<-s.Closed()
	if !undone {
		t.Fatal("setup: the upgrade isn't reported undone")
	}
	if _, err := os.Stat(filepath.Join(dir, "vlt.retired.age")); err != nil {
		t.Fatalf("setup: vlt.retired.age: %v", err)
	}
	if why != store.UndoneOtherKey {
		t.Errorf("UpgradeUndoneReason = %d; want UndoneOtherKey", why)
	}
	msg := upgradeUndoneMessage(why, blocked)
	if strings.Contains(msg, "restore it from a backup") || !strings.Contains(msg, "holds a key the upgrade didn't replace") {
		t.Errorf("message = %q; want it to say vlt.age holds another key, not to restore vlt.retired.age", msg)
	}
}
