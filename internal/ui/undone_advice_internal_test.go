package ui

import (
	"strings"
	"testing"

	"github.com/heyjdp/vlt/internal/store"
)

// unlockedRig returns a rig with its ordinary vault unlocked, for showing
// upgrade reports over the main view.
func unlockedRig(t *testing.T) *appRig {
	t.Helper()
	r := newAppRig(t)
	r.unlock()
	if r.locked() {
		t.Fatalf("the vault did not unlock; the screen says %q", r.screenError())
	}
	return r
}

// The dialog for a report gives the advice for its reason, not the default
// (another passphrase) for every vault, and names the file that blocks
// putting the upgrade back without sending the user to restore
// vlt.retired.age. (Mutants: showUpgradeReport passing a fixed reason, or
// dropping BlockedBy.)
func TestApp_UpgradeReportShowsTheAdviceForItsReason(t *testing.T) {
	tests := []struct {
		name    string
		report  store.UpgradeReport
		want    string
		notWant string
	}{
		{"another passphrase", store.UpgradeReport{Reason: store.UndoneOtherPassphrase}, "passphrase it had before that change", "restore it from a backup"},
		{"no retired key", store.UpgradeReport{Reason: store.UndoneNoRetiredKey}, "restore it from a backup", "passphrase it had before that change"},
		{"another key in vlt.age", store.UpgradeReport{Reason: store.UndoneOtherKey}, "holds a key the upgrade didn't replace", "restore it from a backup"},
		{"a blocking file", store.UpgradeReport{Reason: store.UndoneOtherKey, BlockedBy: "work/stray.age"}, "work/stray.age", "restore it from a backup"},
		{"skipped files", store.UpgradeReport{Skipped: []string{"work/a.age", "work/b.age"}}, "2 file(s) could not be decrypted", "post-quantum"},
		{"skipped file names", store.UpgradeReport{Skipped: []string{"work/a.age", "work/b.age"}}, "work/b.age", "post-quantum"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := unlockedRig(t)

			r.app.showUpgradeReport(tt.report)

			if !r.shownDialogWith(tt.want) {
				t.Errorf("the dialog doesn't say %q", tt.want)
			}
			if r.shownDialogWith(tt.notWant) {
				t.Errorf("the dialog says %q, which belongs to another report", tt.notWant)
			}
		})
	}
}

// The zero report, an ordinary unlock's, shows no dialog.
func TestApp_EmptyUpgradeReportShowsNoDialog(t *testing.T) {
	r := unlockedRig(t)
	before := len(r.window.Canvas().Overlays().List())

	r.app.showUpgradeReport(store.UpgradeReport{})

	if after := len(r.window.Canvas().Overlays().List()); after != before {
		t.Errorf("overlays = %d after an empty report; want %d", after, before)
	}
}

// Each reason's message carries the steps that get the user out of it, not
// only the diagnosis. (Mutants: dropping "Quit older copies", the
// "Until then" workaround, or the lock before the unlock.)
func TestUpgradeUndoneMessage_GivesTheStepsForEachReason(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		why  store.UndoneReason
		want []string
	}{
		{"another passphrase", store.UndoneOtherPassphrase, []string{"quit older copies of vlt", "then lock the vault and unlock it with the passphrase"}},
		{"no retired key", store.UndoneNoRetiredKey, []string{"restore it from a backup", "Until then, secrets on the previous key can be read by unlocking with the passphrase the vault key file takes now"}},
		{"another key", store.UndoneOtherKey, []string{"Quit older copies of vlt", "secrets on that key can be read by unlocking with this passphrase"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := strings.Join(strings.Fields(upgradeUndoneMessage(store.UpgradeReport{Reason: tt.why})), " ")
			for _, want := range tt.want {
				if !strings.Contains(got, want) {
					t.Errorf("message = %q; want it to say %q", got, want)
				}
			}
		})
	}
}
