package ui

import (
	"strings"
	"testing"
)

func TestUpgradeUndoneMessage_NamesTheFileThatBlocksTheUpgrade(t *testing.T) {
	t.Parallel()
	got := upgradeUndoneMessage("work/stray.age")
	for _, want := range []string{"work/stray.age", "isn't one of this vault's secrets, move the file out"} {
		if !strings.Contains(got, want) {
			t.Errorf("message = %q; want it to say %q", got, want)
		}
	}
	if strings.Contains(got, "restore it from a backup") {
		t.Errorf("message = %q; a file on another key isn't a missing retired key", got)
	}
}

func TestUpgradeUndoneMessage_WithoutABlockingFileSaysWhichPassphraseToUse(t *testing.T) {
	t.Parallel()
	got := upgradeUndoneMessage("")
	for _, want := range []string{"the passphrase it had before that change", "vlt.retired.age is missing: restore it from a backup"} {
		if !strings.Contains(got, want) {
			t.Errorf("message = %q; want it to say %q", got, want)
		}
	}
}
