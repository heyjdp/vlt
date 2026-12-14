---
id: F55
title: "Open another vault from the start screens"
aliases:
  - F55
  - Recent vaults
tags:
  - fix
severity: medium
status: done
phase: 16
area: ui
review_finding: "User report (2026-12-14): the server's address changed by DHCP"
files:
  - internal/ui/vaultpicker.go
  - internal/ui/config.go
  - internal/ui/app.go
  - internal/ui/create.go
  - internal/ui/unlock.go
  - internal/ui/vaultpicker_test.go
  - internal/ui/config_test.go
  - internal/ui/apprig_test.go
  - internal/ui/helpers_test.go
  - internal/ui/create_test.go
  - README.md
  - DESIGN.md
  - GLOSSARY.md
  - CHANGELOG.md
depends_on:
  - F17
  - F27
  - F42
created: 2026-12-14
---

# F55: Open another vault from the start screens

Built on the branch `feat/recent-vaults` (c26cb40, then e2020b5 after the first reviews, and aef6d07 after the second), merged into `main` on 2026-12-14 and released in 0.5.0, at the user's request.

## Problem
- **A server that changed address could not be corrected before unlocking.** The user's server got a new address by DHCP (`10.20.20.101` → `10.20.20.109`). vlt showed "Cannot reach the vault's server" with *Retry* and *Use the Vault on This Computer*, and nowhere to type the new address. The only ways out were `VLT_VAULT_DIR`, editing the settings file, or unlocking the local vault and using *Switch Vault* in Settings.
- **The unlock screen offered no other vault.** The create screen had *Open Existing Vault…* and *Use a Vault on a Server…* ([[F17 Open an existing vault from the create screen]], [[F27 Server vaults in the UI]]), but the unlock screen only took the passphrase for the saved location.
- **No memory of vaults used before.** Going back to a vault meant typing or browsing to its location again.

## Change
- **`vaultPicker` (`internal/ui/vaultpicker.go`, new).** On every start screen (unlock, create, error): one location box for a folder or `user@host:/path`, *Open* (or Enter), and an error label; on the unlock and error screens also a folder button that fills the box (it does not open). The create screen has none, since its *Open Existing Vault…* browses already; its box sits under the "Already have a vault…" hint, above that button and *Use a Vault on a Server…*. Labelled "Open another vault" with an empty box on the unlock and create screens (which name their vault already); "Vault location", holding the location that failed as written, on the error screen, so a server that moved is corrected in place.
- **The recent vaults are the box's drop-down.** With recent vaults the box is a `widget.SelectEntry` listing them most recent first, in the form vlt saves (`Location.String`, no `~`); choosing one only fills the box, and *Open* or Enter opens it. Without any, it is a plain `widget.Entry`.
- **What the box accepts (`pickedLocation`).** An empty box, one that doesn't parse, or a relative local path ("Enter the folder's full path, such as ~/vault") is refused with the reason in words, and nothing changes. `~` or `~/…` is the home folder. A local path is cleaned (`/a/./b/` is `/a/b`), so the same folder typed two ways is one recent vault.
- **Recent vaults (`internal/ui/config.go`).** `CommitVault`, which `App` calls after every unlock or create, also puts the location at the front of preference `recentVaults` (a string list), dropping a repeat (by value, so a location written two ways is one entry) and keeping the current vault plus `maxRecentVaults` (3) others. `RecentVaults` returns those others, most recent first, skipping the proposed location and entries that no longer parse. With no list yet (settings from 0.4.2 or earlier), the saved location is its only entry. A location only proposed is never on the list. While `VLT_VAULT_DIR` fixes the location there are none, and nothing is added.
- **`App.useVault` (`internal/ui/app.go`).** A location opened from the box is proposed (`ProposeVault`) and its screen shown as for the saved location: unlock screen if a vault is there, create screen for it if not, error screen if it can't be read. It is saved only once a vault opens there, as for a switch in Settings ([[F42 Settings module]]). `App.newVaultPicker` returns nil while `VLT_VAULT_DIR` fixes the location.
- **Busy screens.** The box and its buttons are disabled with the unlock or create screen while it runs scrypt.
- **Decision: one box with a drop-down, not a separate list.** The first version had a `widget.Select` of recent vaults that switched vault when chosen. The code review found that an arrow key on it switched vault at once, even while disabled (Fyne's `Select.TypedKey` neither checks `Disabled` nor waits for a choice), which could drop an unlock in flight. Choosing now only fills the box.
- **Decision: a typed folder without a vault gets the create screen for it,** like a server location in *Use a Vault on a Server…*; only *Open Existing Vault…* refuses a folder without a vault (it checks first, [[F17 Open an existing vault from the create screen]]).
- **Decision: a typed folder must be a full path.** A relative one would be relative to vlt's working folder (`/` for an app started from the Finder), never what was meant.
- **Decision: three recent vaults,** other than the current one; older ones fall off.
- **Separately (branch `fix/go1.27.5`, merged into this branch, then released in 0.4.2 from `main`; `main`, with age 1.4.0 and Fyne 2.8.4, was merged in d48bcdb):** `govulncheck` reported four standard-library vulnerabilities reachable from vlt's code (GO-2026-7038, GO-2026-7049, GO-2026-7051, GO-2026-7052), fixed by toolchain go1.27.5; `golang.org/x/net` v0.64.0 fixes the two also in x/net (d88323d). `github.com/pkg/sftp` v1.13.13 fixes GO-2026-7077, imported but not called (3be1aa9). CHANGELOG (Security), README and CLAUDE.md were updated in those commits.

## Tests
- `config_test.go` (the Settings module): the last three others, most recent first, the list keeping no more than it offers (`TestSettings_RecentVaultsAreTheLastThreeOthers`); three still offered while a new location is shown (`TestSettings_ThreeAreOfferedWhileANewLocationIsShown`); a vault opened again, even written another way, moves to the front (`TestSettings_ReopeningAVaultMovesItToTheFront`); a proposed location is not remembered (`TestSettings_AProposedLocationIsNotRemembered`); none at first (`TestSettings_NoRecentVaultsAtFirst`); an earlier version's saved location starts the list (`TestSettings_TheSavedLocationStartsTheList`); unparsable and repeated entries skipped (`TestSettings_UnparsableAndRepeatedRecentVaultsAreSkipped`); none, and the saved list unchanged, under `VLT_VAULT_DIR` (`TestSettings_NoRecentVaultsWhileTheEnvironmentFixesTheLocation`).
- `vaultpicker_test.go`: the reported case, `me@10.20.20.101` corrected to `.109` on the error screen, and nothing remembered while nothing opens there (`TestApp_AServerThatMovedIsCorrectedOnTheErrorScreen`); Enter opens the box (`TestApp_EnterInTheLocationBoxOpensIt`); the drop-down's order, choosing only filling the box, *Open* opening it, and the vault left first after unlocking (`TestApp_ARecentVaultIsChosenThenOpened`); no drop-down without recent vaults (`TestApp_NoDropDownWithoutRecentVaults`); the folder button fills the box without opening, and *Open* on a folder without a vault shows the create screen (`TestApp_BrowsingFillsTheLocationBox`); `~` and cleaning (`TestApp_ATypedFolderIsAFullCleanPath`); empty, relative and unparsable locations refused with the reason (`TestApp_ABadLocationIsRefusedWithTheReason`); every start screen offers the box, the folder button only on unlock and error, none under `VLT_VAULT_DIR` (`TestApp_EveryStartScreenOffersAnotherVault`); the box disabled while unlocking or creating (`TestApp_TheLocationBoxWaitsForAnUnlockOrCreate`); a missing folder gets the create screen and nothing is created (`TestApp_AMissingFolderShowsTheCreateScreen`).
- The rig finds the box and every input on screen rather than through App's fields; its `busy` and `usable` include the picker's inputs (`apprig_test.go`).

## Verification
- [x] The new tests pass
- [x] README (features, default location, restoring, vaults on a server with a tip for a changing address, settings file, configuration, test list), DESIGN (`vaultpicker.go`, `config.go`, `unlock.go`, `create.go`, `app.go`), GLOSSARY (*Vault location*, *Recent vaults*), CHANGELOG (Added), [[Unlock Flow]], [[Architecture Overview]]
- [x] First independent code review: an arrow key on the recent-vaults `Select` switched vault at once, even while disabled; fixed in e2020b5 (one location box with a drop-down)
- [x] First tests and tooling review: about 20 surviving mutants (remembering only on commit, the dedupe and caps, Enter, the drop-down's order, the busy state with recent vaults); covered in e2020b5, and the 22 targeted mutants re-run were all killed
- [x] Second independent code review: no bugs. Nits left as they are: a server path written with and without a trailing `/` is two recent vaults (both open the same vault), and a relative name with a colon (`vault:2026`) is read as a server, as `store.ParseLocation` always has
- [x] Second tests and tooling review: tooling clean, no flaky tests (`-race -count=3`); of 72 new mutants, 13 survived, the real gaps (a server path checked as local, `~` alone, `~bob`, no home folder, the label, the drop-down's arrow while busy) covered in aef6d07, the rest equivalent
- [x] `make check` passes on the branch
- [ ] The user tests a build (a server whose address changed; going back to a recent vault): a build was given, but no result was reported before the release
- [x] Merged into `main` (2026-12-14) and released in 0.5.0, at the user's request

## Related
- [[F17 Open an existing vault from the create screen]]
- [[F27 Server vaults in the UI]]
- [[F42 Settings module]]
- [[ADR-002 Vaults on a server over the system ssh]]
- [[Unlock Flow]]
- [[Roadmap]]
