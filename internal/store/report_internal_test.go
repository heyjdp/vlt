package store

import "testing"

// A report says the upgrade is undone exactly when it has a reason, and
// carries the blocking file only while the upgrade is undone. (Mutants:
// Undone always false; UpgradeReport copying undoneWhy or undoneBy when the
// upgrade was put back.)
func TestUpgradeReport_IsUndoneOnlyWithAReason(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		s          *Store
		want       UpgradeReport
		wantUndone bool
	}{
		{"nothing to tell", &Store{}, UpgradeReport{}, false},
		{"undone", &Store{keys: keySet{undone: true, undoneWhy: UndoneOtherPassphrase}}, UpgradeReport{Reason: UndoneOtherPassphrase}, true},
		{
			"blocked", &Store{keys: keySet{undone: true, undoneWhy: UndoneOtherKey, undoneBy: "work/stray.age"}},
			UpgradeReport{Reason: UndoneOtherKey, BlockedBy: "work/stray.age"},
			true,
		},
		{"undone without a reason", &Store{keys: keySet{undone: true}}, UpgradeReport{Reason: UndoneOtherPassphrase}, true},
		{"put back", &Store{keys: keySet{undone: false, undoneWhy: UndoneOtherKey, undoneBy: "work/stray.age"}}, UpgradeReport{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := tt.s.UpgradeReport()
			if got.Reason != tt.want.Reason || got.BlockedBy != tt.want.BlockedBy || got.Undone() != tt.wantUndone {
				t.Errorf("UpgradeReport() = %+v, Undone %v; want %+v, Undone %v", got, got.Undone(), tt.want, tt.wantUndone)
			}
		})
	}
}

// The report's Skipped list is the report's own: changing it doesn't
// change what the Store reports next. (Mutant: returning s.skipped itself.)
func TestUpgradeReport_SkippedIsACopy(t *testing.T) {
	t.Parallel()
	s := &Store{skipped: []string{"a.age", "b.age"}}

	r := s.UpgradeReport()
	r.Skipped[0] = "changed"

	if got := s.UpgradeReport().Skipped[0]; got != "a.age" {
		t.Errorf("Skipped[0] = %q after changing an earlier report; want a.age", got)
	}
}
