package ui

import (
	"strings"
	"testing"

	"github.com/heyjdp/vlt/internal/store"
)

// A change met by another copy's upgrade (ErrUpgradedMeanwhile) says which
// passphrase to use either way: the current one, then change it again; the
// new one if the current one is refused. It doesn't fall through to the
// generic "may or may not" text. (Killed mutant: dropping the advice for a
// refused current passphrase.)
func TestPassphraseChangeFailure_AnUpgradeMeanwhileSaysWhichPassphraseToUse(t *testing.T) {
	t.Parallel()
	got := passphraseChangeFailure(changeFailed(store.MaybeChanged, store.ErrUpgradedMeanwhile))
	for _, want := range []string{
		"with your current passphrase",
		"then change the passphrase again.",
		"If your current passphrase is refused, the change was made: use the new one.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("passphraseChangeFailure = %q; want it to say %q", got, want)
		}
	}
	if strings.Contains(got, "may or may not") {
		t.Errorf("passphraseChangeFailure = %q; want the specific advice, not the generic one", got)
	}
}
