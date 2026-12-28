---
id: F56
title: "One format-upgrade report"
aliases:
  - F56
  - Upgrade report
tags:
  - fix
severity: low
status: done
phase: 17
area: store
review_finding: "Architecture review (2026-12-28), candidate 1: the format upgrade's result crossed into the UI as four accessors"
files:
  - internal/store/vault.go
  - internal/store/store.go
  - internal/store/migrate.go
  - internal/store/report_internal_test.go
  - internal/ui/app.go
  - internal/ui/undone_internal_test.go
  - internal/ui/undone_advice_internal_test.go
  - internal/ui/undone_message_internal_test.go
  - internal/ui/undone_retired_internal_test.go
  - internal/ui/undone_dialog_internal_test.go
  - internal/ui/undone_reason_internal_test.go
  - internal/store/keycopy_internal_test.go
  - internal/store/pq_internal_test.go
  - internal/store/migrate_test.go
  - internal/store/migrate_internal_test.go
  - internal/store/keycopy_stuck_internal_test.go
  - internal/store/keycopy_retry_internal_test.go
  - internal/store/keycopy_restore_internal_test.go
  - internal/store/keycopy_reasons_internal_test.go
  - internal/store/keycopy_lostreply_internal_test.go
  - internal/store/keycopy_layout_internal_test.go
  - internal/store/keycopy_guards_internal_test.go
  - internal/store/keycopy_abandon_more_internal_test.go
  - DESIGN.md
  - vault-vlt/Decisions/ADR-003 Post-quantum vault key.md
depends_on:
  - F54
created: 2026-12-28
---

# F56: One format-upgrade report

Built on the branch `refactor/upgrade-report`, from the architecture review of 2026-12-28 (candidate 1, its top recommendation).

## Problem
- **The format upgrade's result crossed into the UI as four accessors.** After an unlock, `App.unlocked` asked the Store `SkippedFiles`, `UpgradeUndone`, `UpgradeUndoneReason` and `UpgradeBlockedBy`, and `upgradeUndoneMessage` took the reason and the blocking file apart again. One caller, one value, split four ways.
- **Store and UI changed together.** `app.go` changed with `vault.go` in about one commit in ten of the 120 before this one, and several store fixes for [[F54 Post-quantum vault key]] also had to edit the App.
- **UI tests forged vault files.** To show each dialog, three UI test files generated keys and wrote `vlt.age`, `vlt.keycopy.age` and `vlt.retired.age` by hand, so the UI tests knew the on-disk layout of [[ADR-003 Post-quantum vault key]].

## Change
- **`store.UpgradeReport` (`internal/store/vault.go`).** One value: `Skipped` (the legacy files a format-1 migration left), `Reason` (`NotUndone` or why the upgrade can't be put back) and `BlockedBy` (the secret file that stops it), with `Undone()`. `Store.UpgradeReport` returns it; `Skipped` is a copy, and `Reason` and `BlockedBy` are empty once the upgrade is put back. An upgrade undone with no recorded reason (which nothing sets) is reported as `UndoneOtherPassphrase`, the advice the App gave for it before. It replaces the four accessors.
- **The App renders the report (`internal/ui/app.go`).** `showOutcome` passes the opened Store's report to `unlocked`, and `showUpgradeReport` shows its dialogs; `upgradeUndoneMessage` takes the report. The App asks the Store nothing else about the upgrade.
- **Decision: the report is not a field of the opener's outcome.** The review suggested carrying it in `openOutcome`. That struct is passed by value, and a field (even a pointer) took it to the size `gocritic`'s `hugeParam` reports. The App asks the Store once, where it handles the outcome, which keeps the one seam.

## Tests
- `internal/store/report_internal_test.go`: undone exactly with a reason, and the blocking file only while undone, and an undone upgrade with no recorded reason reported with the other-passphrase advice rather than hidden (`TestUpgradeReport_IsUndoneOnlyWithAReason`); `Skipped` is a copy (`TestUpgradeReport_SkippedIsACopy`).
- The store's upgrade tests assert the report (`UpgradeReport().Reason`, `.BlockedBy`, `.Skipped`, `.Undone()`) where they asserted the accessors. Two are renamed for it: `TestUpgradeUndoneReason_IsNotUndoneOnceTheUpgradeIsPutBack` and `TestUpgradeUndoneReason_IsOtherKeyWhenASecretBlocksPuttingTheUpgradeBack` are now `TestUpgradeReport_Reason…`.
- `undone_advice_internal_test.go`: each report's dialog, built from the report value over an unlocked ordinary vault: each reason's advice, the blocking file without "restore it from a backup", the skipped files, counted and named (`TestApp_UpgradeReportShowsTheAdviceForItsReason`); no dialog for the zero report (`TestApp_EmptyUpgradeReportShowsNoDialog`).
- Two tests still go from vault files to the dialogs, so the whole report is shown to cross: a blocked vault names its blocking file and not "restore it from a backup" (`TestApp_UnlockingAVaultWhoseUpgradeIsBlockedNamesTheBlockingFile`, a non-default reason and `BlockedBy` together), and a format-1 vault lists the file its migration skipped (`TestApp_UnlockingALegacyVaultListsTheFilesItSkipped`, new). The tests and tooling review found that the first version kept only the other-passphrase end-to-end test, which a report cut to its reason passed. `TestApp_UnlockingAVaultWhoseUpgradeWasUndoneExplainsHowToRecover` (with `undoneVault`) and the App test built on `undoneVaultFor` are replaced by these and the report table above; `TestUpgradeUndoneMessage_SaysVltAgeHoldsAnotherKeyWhenTheRetiredKeyIsPresent`, a UI copy of a store scenario, is removed, since the store covers it (`TestOpen_AnUndoneUpgradeWithAnotherOldKeyIsLeftAlone`) and the message test covers its advice.

## Verification
- [x] `go test -race -shuffle=on ./...`, `go vet` and `golangci-lint` (v2.15.0) pass
- [x] DESIGN (`vault.go`, `migrate.go`), [[F54 Post-quantum vault key]] (a follow-up line), [[ADR-003 Post-quantum vault key]] (the reason's name)
- [x] Independent code review: no bugs; an undone upgrade with no recorded reason is now reported rather than hidden, and the rule is written on the field
- [x] Tests and tooling review: no store coverage lost; three surviving UI mutants (the report cut to its reason, `Skipped` dropped, file names dropped) are killed by the two end-to-end tests and the named-files row
- [x] Documentation review: DESIGN's `vault.go` entry, this note's files and tests, a follow-up line in [[F54 Post-quantum vault key]]
- [x] Merged into `main` (2026-12-28)

## Related
- [[F54 Post-quantum vault key]]
- [[ADR-003 Post-quantum vault key]]
- [[Roadmap]]
