package ui

import (
	"strings"
	"testing"

	"github.com/heyjdp/vlt/internal/store"
)

// The advice for an upgrade undone under another passphrase names the
// file the old secrets are read with, vlt.retired.age, so the user keeps
// it. (Mutant: the message dropping it.)
func TestUpgradeUndoneMessage_OtherPassphraseNamesTheRetiredKey(t *testing.T) {
	t.Parallel()
	got := strings.Join(strings.Fields(upgradeUndoneMessage(store.UpgradeReport{Reason: store.UndoneOtherPassphrase})), " ")
	if !strings.Contains(got, "vlt.retired.age, which holds the vault's previous key") {
		t.Errorf("message = %q; want it to name vlt.retired.age", got)
	}
}
