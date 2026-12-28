---
id: F56
title: "One format-upgrade report"
aliases:
  - F56
  - Upgrade report
tags:
  - fix
severity: low
status: in-progress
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
  - DESIGN.md
depends_on:
  - F54
created: 2026-12-28
---

# F56: One format-upgrade report

Built on the branch `refactor/upgrade-report`, from the architecture review of 2026-12-28 (candidate 1, its top recommendation).

## Problem
- **The format upgrade's result crossed into the UI as four accessors.** After an unlock, `App.unlocked` asked the Store `SkippedFiles`, `UpgradeUndone`, `UpgradeUndoneReason` and `UpgradeBlockedBy`, and `upgradeUndoneMessage` took the reason and the blocking file apart again. One caller, one value, split four ways.
- **Store and UI changed together.** `app.go` changed with `vault.go` in 18 of the last 120 commits, and several store fixes for [[F54 Post-quantum vault key]] also had to edit the App.
- **UI tests forged vault files.** To show each dialog, three UI test files generated keys and wrote `vlt.age`, `vlt.keycopy.age` and `vlt.retired.age` by hand, so the UI tests knew the on-disk layout of [[ADR-003 Post-quantum vault key]].

## Change
- **`store.UpgradeReport` (`internal/store/vault.go`).** One value: `Skipped` (the legacy files a format-1 migration left), `Reason` (`NotUndone` or why the upgrade can't be put back) and `BlockedBy` (the secret file that stops it), with `Undone()`. `Store.UpgradeReport` returns it; `Skipped` is a copy, and `Reason` and `BlockedBy` are empty once the upgrade is put back. It replaces the four accessors.
- **The App renders the report (`internal/ui/app.go`).** `showOutcome` passes the opened Store's report to `unlocked`, and `showUpgradeReport` shows its dialogs; `upgradeUndoneMessage` takes the report. The App asks the Store nothing else about the upgrade.
- **Decision: the report is not a field of the opener's outcome.** The review suggested carrying it in `openOutcome`. That struct is passed by value, and a field (even a pointer) took it to the size `gocritic`'s `hugeParam` reports. The App asks the Store once, where it handles the outcome, which keeps the one seam.

## Tests
- `internal/store/report_internal_test.go`: undone exactly with a reason, and the blocking file only while undone (`TestUpgradeReport_IsUndoneOnlyWithAReason`); `Skipped` is a copy (`TestUpgradeReport_SkippedIsACopy`).
- The store's upgrade tests assert the report (`UpgradeReport().Reason`, `.BlockedBy`, `.Skipped`, `.Undone()`) where they asserted the accessors.
- `undone_advice_internal_test.go`: each report's dialog, built from the report value over an unlocked ordinary vault: each reason's advice, the blocking file without "restore it from a backup", the skipped files (`TestApp_UpgradeReportShowsTheAdviceForItsReason`); no dialog for the zero report (`TestApp_EmptyUpgradeReportShowsNoDialog`).
- One test still goes from vault files to the dialog, so the wiring is covered (`TestApp_UnlockingAVaultWhoseUpgradeWasUndoneExplainsHowToRecover`). `blockedUndoneVault`, `undoneVaultFor` and the UI copy of the store's other-key scenario are gone; the store covers that scenario (`TestOpen_AnUndoneUpgradeWithAnotherOldKeyIsLeftAlone`).

## Verification
- [x] `go test -race -shuffle=on ./...`, `go vet` and `golangci-lint` (v2.15.0) pass
- [x] DESIGN (`migrate.go`), [[ADR-003 Post-quantum vault key]] (the reason's name)
- [ ] Independent code, tests and tooling, and documentation reviews
- [ ] Merged into `main`

## Related
- [[F54 Post-quantum vault key]]
- [[ADR-003 Post-quantum vault key]]
- [[Roadmap]]
