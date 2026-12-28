package ui

import (
	"strings"
	"testing"

	"github.com/heyjdp/vlt/internal/store"
)

func TestUpgradeUndoneMessage_NamesTheFileThatBlocksTheUpgrade(t *testing.T) {
	t.Parallel()
	got := upgradeUndoneMessage(store.UpgradeReport{Reason: store.UndoneOtherKey, BlockedBy: "work/stray.age"})
	for _, want := range []string{"work/stray.age", "isn't one of this vault's secrets, move the file out"} {
		if !strings.Contains(got, want) {
			t.Errorf("message = %q; want it to say %q", got, want)
		}
	}
	if strings.Contains(got, "restore it from a backup") {
		t.Errorf("message = %q; a file on another key isn't a missing retired key", got)
	}
}

func TestUpgradeUndoneMessage_SaysWhatToDoForEachReason(t *testing.T) {
	t.Parallel()
	tests := []struct {
		why     store.UndoneReason
		want    string
		notWant string
	}{
		{store.UndoneOtherPassphrase, "unlock it with the passphrase it had before that change", "restore it from a backup"},
		{store.UndoneNoRetiredKey, "vlt.retired.age, which holds the vault's previous key, is missing or can't be read: restore it from a backup", "before that change"},
		{store.UndoneOtherKey, "holds a key the upgrade didn't replace", "restore"},
	}
	for _, tt := range tests {
		got := upgradeUndoneMessage(store.UpgradeReport{Reason: tt.why})
		if !strings.Contains(got, tt.want) || strings.Contains(got, tt.notWant) {
			t.Errorf("message for %d = %q; want it to say %q and not %q", tt.why, got, tt.want, tt.notWant)
		}
	}
}
