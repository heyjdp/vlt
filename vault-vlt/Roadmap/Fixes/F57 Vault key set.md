---
id: F57
title: "Vault key set"
aliases:
  - F57
  - Vault key set
tags:
  - fix
severity: low
status: done
phase: 18
area: store
review_finding: "Architecture review (2026-12-28), candidate 2: the Store's key state was a dozen fields whose combinations three files read"
files:
  - internal/store/keyset.go
  - internal/store/keyset_internal_test.go
  - internal/store/store.go
  - internal/store/vault.go
  - internal/store/migrate.go
  - internal/crypto/vault.go
  - internal/crypto/recipients_test.go
  - internal/store/report_internal_test.go
  - internal/store/export_test.go
  - internal/store/keycopy_abandon_internal_test.go
  - internal/store/keycopy_abandon_more_internal_test.go
  - internal/store/keycopy_commit_internal_test.go
  - internal/store/keycopy_copies_internal_test.go
  - internal/store/keycopy_guards_internal_test.go
  - internal/store/keycopy_internal_test.go
  - internal/store/keycopy_laterchange_internal_test.go
  - internal/store/keycopy_lostreply_internal_test.go
  - internal/store/keycopy_passphrase_internal_test.go
  - internal/store/keycopy_races_internal_test.go
  - internal/store/keycopy_reasons_internal_test.go
  - internal/store/keycopy_restore_internal_test.go
  - internal/store/keycopy_retry_internal_test.go
  - internal/store/keycopy_stuck_internal_test.go
  - internal/store/migrate_internal_test.go
  - internal/store/pq_internal_test.go
  - internal/store/races_internal_test.go
  - internal/store/retired_internal_test.go
  - internal/store/upgrade_internal_test.go
  - DESIGN.md
depends_on:
  - F56
  - F54
created: 2026-12-28
---

# F57: Vault key set

Built on the branch `refactor/vault-key-set`, on top of `refactor/upgrade-report` ([[F56 One format-upgrade report]]), from the architecture review of 2026-12-28 (candidate 2). Structural only: no behaviour changes.

## Problem
- **The Store's key state was a dozen fields.** `Store` carried the vault key (`id`) and twelve fields of format-upgrade state beside it (`retired`, `pqKey`, `restoreKey`, `undone`, `undoneWhy`, `undoneBy`, `oldKeyUnverified`, `rekeepRetired`, `damagedKeyCopy`, `rewritePending`, `migrated`, `wrappedKey`), set by the steps of [[F54 Post-quantum vault key]].
- **Three questions were answered by combinations of them, in three files.** Which key opens a file (`Store.decrypt`, `store.go`), whether a secret may be saved (`Store.seal`, `store.go`) and whether the passphrase may change (`changePassphrase`, `vault.go`) each read their own mix of flags, which `migrate.go` (`commitNewKey`, `holdKeyCopy`, `openKeyCopy`, `restoreUpgrade`) set by assigning several fields at once.
- **The store parsed age headers.** `hasStanza` looked for the `X25519`, `mlkem768x25519` and `scrypt` stanza names in a file's header, age knowledge outside `internal/crypto`.

## Change
- **`keySet` (`internal/store/keyset.go`).** One unexported struct holds the vault key, the retired key, the key copy's key (`pqKey`), the key copy to write back (`restoreKey`, `oldKeyUnverified`, `rekeepRetired`) and the undone status (`undone`, `undoneWhy`, `undoneBy`). It answers `open` (was `Store.decrypt`), `maySave` (the refusals at the top of `Store.seal`), `mayChangePassphrase` (those of `changePassphrase`), `undoneStatus` (for `Store.UpgradeReport`) and `zero` (for `ZeroKey`), and encrypts to the vault key (`encrypt`). `Store` holds it as `keys`.
- **Transitions are methods.** `migrate.go` and `vault.go` move the set between states with `holdRetired`, `upgradeTo`, `holdKeyCopy`, `planRestore`, `assumeOldKey`, `markUndone` and `restored`, instead of assigning its fields; reads that file steps need (a key to wrap or check, the restore plan's flags) stay plain field reads in the package. Predicates name the rest of `upgradeKey`'s switch: `restorePending`, `holdsKeyCopy`, `hasRetired`, `postQuantum`.
- **`crypto.RecipientsOf` (`internal/crypto/vault.go`).** Reports which kinds of recipient stanza a file's header holds (`Recipients{X25519, PostQuantum, Passphrase}`), with the same text match `hasStanza` made. The store's `hasStanza` and `encryptedToPassphrase` are removed.
- **Decision: file and sequence state stays on `Store`.** `wrappedKey` (vlt.age's bytes), `rewritePending` (vlt.json's flag), `migrated` (this Open finished a format-1 migration), `damagedKeyCopy` (a key copy file to replace) and `skipped` are about files and the order of steps, not about which key reads what; moving them would make the key set know the files.
- **Decision: flags, not a state machine.** The combinations aren't a line of states: an undone upgrade combines with a held key copy (`UndoneOtherKey` keeps reading post-quantum files), with a pending restore and an assumed old key (a blocked restore refuses saves with `errRestorePending` but the passphrase with `ErrUpgradeUndone`), or with nothing. Named states would have had to encode each combination; the struct keeps the flags and puts every question about them in one file.
- **Decision: `undone` is set in each branch of `holdKeyCopy`, not set first and cleared.** It used to be set to `true` with `UndoneOtherPassphrase` before the unwrap and cleared in three branches; now `markUndone` is called only in the two branches that end undone, and nothing clears `undone`. Only `undoneWhy` differs, left `NotUndone` instead of `UndoneOtherPassphrase` when not undone, which nothing reads (`undoneStatus` ignores it then).
- **Decision: the key set needs no lock.** It is set up and changed only while `Open` builds the Store, before it is returned, as the Store's fields were; afterwards only `crypto.Identity.Zero` runs on its keys, which is safe at any time.

## Tests
- `internal/store/keyset_internal_test.go`, without files or scrypt: each state `Open` leaves a key set in (format 2; a new vault; upgraded with and without the retired key; just committed; undone with the key copy under another passphrase; the key copy held, to be put back, with its retired key kept again, or beside another X25519 key; opened through the key copy with the retired key lost, with the old key assumed, and blocked by a secret; put back both ways), built with the transitions, opening a file on the old key and one on the post-quantum key, and what `maySave`, `mayChangePassphrase` and `undoneStatus` answer (`TestKeySet_AnswersWhatEachStateAllows`); what it encrypts goes to the vault key (`TestKeySet_EncryptsToTheVaultKey`); `restored` hands over the key copy and swaps the keys (`TestKeySet_RestoredHandsOverTheKeyCopyAndSwapsTheKeys`); `zero` zeroes all three keys (`TestKeySet_ZeroZeroesEveryKey`). Five mutants of `keyset.go` (each refusal dropped or loosened, `oldKeyUnverified` not set or not cleared) fail it.
- `internal/crypto/recipients_test.go`: each kind of real file (`TestRecipientsOf_NamesTheKindOfKeyAFileIsEncryptedTo`), and only the header's stanza lines count (`TestRecipientsOf_ReadsOnlyTheHeadersStanzaLines`).
- The store's existing suite is unchanged in what it asserts. Tests that read the Store's keys (`s.id`, `s.retired`) or built a Store with undone fields read and build them through `keys` instead; comments naming the old fields name the new ones.

## Verification
- [x] `go test -race -shuffle=on -timeout 10m ./...`, `go vet` and `golangci-lint` (v2.15.0, `run` and `fmt --diff`) pass
- [x] DESIGN (`crypto/vault.go`, `store.go`, `vault.go`, `migrate.go`, the new `keyset.go`, the layout tree), README (the file tree, the crypto and store test lists), [[Architecture Overview]], a follow-up line in [[F54 Post-quantum vault key]]
- [x] Independent code review: no bugs; every function compared with the code before, and the holdKeyCopy restructure equivalent (it runs only on a new Store)
- [x] Tests and tooling review: the store test edits are only renames; of 39 keySet mutants three survived, one real (a file on neither key sent to the retired key's branch), now killed by a passphrase file and a non-age file in every state; `RecipientsOf` checked against stanza text mid-line
- [x] Documentation review: README's tree and test lists, the [[Architecture Overview]], DESIGN's `keyset.go` entry (the order in `open`), and follow-up lines in [[F54 Post-quantum vault key]]
- [x] Merged into `main` (2026-12-28)

## Related
- [[F56 One format-upgrade report]]
- [[F54 Post-quantum vault key]]
- [[ADR-003 Post-quantum vault key]]
- [[Roadmap]]
