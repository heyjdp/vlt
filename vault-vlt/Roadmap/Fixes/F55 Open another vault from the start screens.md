---
id: F55
title: "Open another vault from the start screens"
aliases:
  - F55
  - Recent vaults
tags:
  - fix
severity: medium
status: in-progress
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
  - internal/ui/recent_test.go
  - internal/ui/apprig_test.go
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

Built on the branch `feat/recent-vaults` (c26cb40), for the next release. ==Not merged into `main`==: it is held for the user to test a build first.

## Problem
- **A server that changed address could not be corrected before unlocking.** The user's server got a new address by DHCP (`10.20.20.101` → `10.20.20.109`). vlt showed "Cannot reach the vault's server" with *Retry* and *Use the Vault on This Computer*, and nowhere to type the new address. The only ways out were `VLT_VAULT_DIR`, editing the settings file, or unlocking the local vault and using *Switch Vault* in Settings.
- **The unlock screen offered no other vault.** The create screen had *Open Existing Vault…* and *Use a Vault on a Server…* ([[F17 Open an existing vault from the create screen]], [[F27 Server vaults in the UI]]), but the unlock screen only took the passphrase for the saved location.
- **No memory of vaults used before.** Going back to a vault meant typing or browsing to its location again.

## Change
- **`vaultPicker` (`internal/ui/vaultpicker.go`, new).** On the unlock screen and the error screen: a box for a folder or `user@host:/path`, a folder button that fills the box (it does not open), *Open* (or Enter), the recent vaults and an error label. Labelled "Open another vault" with an empty box on the unlock screen (which already names its vault); "Vault location", holding the location that failed as written, on the error screen, so a server that moved is corrected in place. An empty box or one that doesn't parse is refused with the reason in words; nothing changes.
- **Recent vaults (`internal/ui/config.go`).** `CommitVault`, which `App` calls after every unlock or create, also puts the location at the front of preference `recentVaults` (a string list), dropping a repeat (by value, so a location written two ways is one entry) and keeping the current vault plus `maxRecentVaults` (3) others. `RecentVaults` returns those others, most recent first, skipping the proposed location and entries that no longer parse. With no list yet (settings from 0.4.1 or earlier), the saved location is its only entry. A location only proposed is never on the list. While `VLT_VAULT_DIR` fixes the location there are none, and nothing is added.
- **`App.useVault` (`internal/ui/app.go`).** A location or recent vault chosen on a start screen is proposed (`ProposeVault`) and its screen shown as for the saved location: unlock screen if a vault is there, create screen for it if not, error screen if it can't be read. It is saved only once a vault opens there, as for a switch in Settings ([[F42 Settings module]]). `App.newVaultPicker` returns nil while `VLT_VAULT_DIR` fixes the location.
- **Create screen (`internal/ui/create.go`).** Gets the recent vaults only, beside *Open Existing Vault…* and *Use a Vault on a Server…*, under the same hint and only when those buttons are offered; disabled while busy.
- **Unlock screen (`internal/ui/unlock.go`).** Shows the picker under the *Unlock* button; it is disabled with the screen while scrypt runs.
- **Decision: a typed folder without a vault gets the create screen for it,** like a server location in *Use a Vault on a Server…*; only *Open Existing Vault…* refuses a folder without a vault (it checks first, [[F17 Open an existing vault from the create screen]]).
- **Decision: three recent vaults,** other than the current one; older ones fall off.
- **Separately (d88323d, branch `fix/go1.27.5`, merged into this branch):** `govulncheck` reported four standard-library vulnerabilities reachable from vlt's code (GO-2026-7038, GO-2026-7049, GO-2026-7051, GO-2026-7052), fixed by toolchain go1.27.5; `golang.org/x/net` v0.64.0 fixes the two also in x/net. CHANGELOG (Security), README and CLAUDE.md were updated in that commit.

## Tests
- `recent_test.go`: the last three others, most recent first (`TestSettings_RecentVaultsAreTheLastThreeOthers`); a vault opened again, even written another way, moves to the front (`TestSettings_ReopeningAVaultMovesItToTheFront`); a proposed location is not remembered (`TestSettings_AProposedLocationIsNotRemembered`); an earlier version's saved location starts the list (`TestSettings_TheSavedLocationStartsTheList`); unparsable entries skipped (`TestSettings_UnparsableRecentVaultsAreSkipped`); none, and the saved list unchanged, under `VLT_VAULT_DIR` (`TestSettings_NoRecentVaultsWhileTheEnvironmentFixesTheLocation`).
- `vaultpicker_test.go`: the reported case, `me@10.20.20.101` corrected to `.109` on the error screen (`TestApp_AServerThatMovedCanBeCorrectedOnTheErrorScreen`); a recent vault chosen on the unlock screen, and the vault left first among the recent ones after unlocking it (`TestApp_ChoosingARecentVaultShowsItsUnlockScreen`); the folder button fills the box without opening, and *Open* on a folder without a vault shows the create screen (`TestApp_BrowsingFillsTheLocationToOpen`); an empty or unparsable location refused with the reason (`TestApp_ABadLocationIsRefusedWithTheReason`); every start screen offers another vault, none under `VLT_VAULT_DIR` (`TestApp_EveryStartScreenOffersAnotherVault`); the create screen opens a recent vault (`TestApp_TheCreateScreenOpensARecentVault`).
- The rig's `busy` and `usable` now include the picker's inputs and the create screen's recent list (`apprig_test.go`).

## Verification
- [x] The twelve new tests pass
- [x] README (features, default location, restoring, vaults on a server with a tip for a changing address, settings file, configuration, test list), DESIGN (`vaultpicker.go`, `config.go`, `unlock.go`, `create.go`, `app.go`), GLOSSARY (*Vault location*, *Recent vaults*), CHANGELOG (Added), [[Unlock Flow]], [[Architecture Overview]]
- [ ] Independent code review
- [ ] Tests and tooling review
- [ ] `make check` passes on the branch
- [ ] The user tests a build (a server whose address changed; switching between recent vaults)
- [ ] Merged into `main`

## Related
- [[F17 Open an existing vault from the create screen]]
- [[F27 Server vaults in the UI]]
- [[F42 Settings module]]
- [[ADR-002 Vaults on a server over the system ssh]]
- [[Unlock Flow]]
- [[Roadmap]]
