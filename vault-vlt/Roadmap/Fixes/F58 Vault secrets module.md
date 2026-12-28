---
id: F58
title: "Vault secrets module"
aliases:
  - F58
  - Vault secrets
tags:
  - fix
severity: low
status: done
phase: 18
area: ui
review_finding: "Architecture review (2026-12-28), candidate 3: one module for the open vault's secrets; an import could run alongside a save or delete"
files:
  - internal/ui/secrets.go
  - internal/ui/secrets_test.go
  - internal/ui/operations.go
  - internal/ui/detail.go
  - internal/ui/detail_test.go
  - internal/ui/fileops.go
  - internal/ui/fileops_test.go
  - internal/ui/list.go
  - internal/ui/list_test.go
  - internal/ui/mainview.go
  - internal/ui/mainview_test.go
  - internal/ui/settings.go
  - CHANGELOG.md
  - DESIGN.md
  - README.md
depends_on:
  - F56
  - F52
created: 2026-12-28
---

# F58: Vault secrets module

Built on the branch `refactor/vault-secrets`, on top of `refactor/upgrade-report` ([[F56 One format-upgrade report]]), from the architecture review of 2026-12-28 (candidate 3). A bug the review's reading turned up is fixed first, in its own commit.

## Problem
- **An import could run alongside a save or delete.** `opSecretChange` is "saving or deleting a secret, which must not interleave", and the detail panel claimed it for both. `FileOps.importSecret` (the import's `Create`) and the replace it asks for (`Update`) set no kind, though they run on the same session operations, so an import confirmed while a save or delete ran, or a save asked for while an import ran, went ahead at the same time.
- **Every panel held the concrete store.** The detail panel, the list, file operations and the main view each held `*store.Store`, and each applied the secret-change rule itself: the bug above is what that allows.
- **`store.ExistsError` was read twice, with different code.** The detail panel's `saveFailed` (errors.Is, then errors.As, then errors.Is again) and file import's `askReplace` (errors.As, then `Existing == nil`, then `Existing.Name != secret.Name`) each decided what a taken file meant: a name in use, a file now held by a differently named secret, or a file that can't be read.
- **Settings' seam was half real.** `vaultChanger` was the UI's only interface on the vault, but `NewSettingsScreen` took `*store.Store`, and tests swapped the field after construction.

## Change
- **The fix (`internal/ui/fileops.go`, `operations.go`).** The import's create and its replace claim `opSecretChange`, as saves and deletes do. Whichever of them comes second is refused, and the status bar says "Please wait for the current operation to finish", as for a second save. `opSecretChange`'s comment names imports. CHANGELOG has a *Fixed* entry.
- **`vaultSecrets` (`internal/ui/secrets.go`).** The one module the main view changes and reads the open vault's secrets through: `create`, `update`, `remove` and `load`. Each change runs on the session's operations as `opSecretChange`, so the rule lives in one place; `load` runs on their runner and is not a change. Callers describe a change with `secretChange` (`doing`, `progress`, `control`, `taken`, `failed`).
- **`secretStore`, the seam.** `Create`, `Update`, `Delete`, `Contents`, defined in `secrets.go` where `vaultSecrets` uses them. `*store.Store` is one adapter; `fakeSecrets` (`secrets_test.go`), an in-memory vault that keeps the store's contract the view depends on, is the second. `mainViewDeps.store` is a `secretStore`.
- **`fileTaken`, one reading of `ExistsError`.** `takenFile` reads the store's refusal once: `takenBySameName`, `takenByOtherName` or `takenUnreadable`, with the secret holding the file and why it couldn't be read. A change's `taken` callback is told it; anything else goes to `failed` or the error dialog. The detail panel (`saveRefused`) and import (`askReplace`) word it for their case.
- **Panels call the module.** `DetailView`, `SecretList` and `FileOps` hold `*vaultSecrets` (a field named `vault`) instead of `*store.Store`; `newMainView` builds one over `d.store` and `d.ops` and gives it to all three.
- **Decision: refuse, don't queue.** `operations` refuses an operation whose kind is running; it doesn't queue it. A refused import has already asked for its file and group, so the user picks the file again. Queueing would be a new behaviour of `operations` for every kind; the refusal is what a second save already does, and the status bar says why.
- **Decision: the interface is on the store side.** Panels hold the concrete `*vaultSecrets` (one module in the same package, one implementation); the seam with two adapters is `secretStore`, under it. An interface over `vaultSecrets` would have one implementation and hide the rule it exists to own.
- **Decision: only `*store.ExistsError` is a taken file.** The detail panel also matched a bare `store.ErrSecretExists`; the store never returns one (its doc says both refusals are an `*ExistsError`), so `takenFile` reads only the typed error. With the real store nothing changes.
- **Decision: Settings takes the interface.** `NewSettingsScreen` takes a `vaultChanger` instead of `*store.Store`: one parameter's type, callers unchanged. It lets a main view over `fakeSecrets` build its Settings screen on a `fakeVault`. The passphrase change, move and switch stay in Settings (they are vault changes, not secret changes), and `changePassphraseOn` still swaps the field, since it goes through the App's own Settings.
- **Decision: wording unchanged.** Every message is the same as before; no two said the same thing for the same case.

## Tests
- `fileops_test.go`: an import while a save runs, a save while an import runs, and an import that replaces while a delete runs: the second is refused with the wait message, and once the first has run the vault holds only its change (`TestMainView_ImportsAndSecretChangesRunOneAtATime`). Written first; before the fix all three ran both changes (the replace stored "v2", the save stored "new", the import was saved).
- `secrets_test.go`: what holds a taken file, read the same way for every caller, on the fake and on a real vault: a create under a name in use, a create under a name sharing its file, an update of a file now held by another name, and a create over a file that can't be read (`TestVaultSecrets_ATakenFileSaysWhatHoldsIt`).
- `detail_test.go`: a new secret whose name differs only in case or punctuation from one in its group asks for another name, in the panel's words (`TestDetailView_NewSecretWithATakenNameAsksForAnother`, new: a characterization test added before the wording moved).
- Over `fakeSecrets` (`newFakeView`): the main view's show, save, create, delete and import tests; the detail panel's save over a file now held by another secret (no second store opened to replace it); the list's failed load with *Retry* (no longer skipped on Windows or as root, since it needs no folder permissions) and its skipped files with *Details…*; and the one-at-a-time test above. The rest keep the temporary vault.

## Verification
- [x] `go test -race -shuffle=on -timeout 10m ./...`, `go vet` and `golangci-lint` (v2.15.0, `run` and `fmt --diff`) pass
- [x] DESIGN (`secrets.go`, `operations.go`, `mainview.go`, `list.go`, `detail.go`, `fileops.go`, `settings.go`), README (import one at a time, the test list, the file tree), CHANGELOG (*Fixed*), [[Architecture Overview]], a follow-up line in [[F41 Operations]]
- [x] Independent code review: no bugs; the fix covers every secret-changing path, and the taken-file reading matches both old call sites (a bare `ErrSecretExists` is never returned)
- [x] Tests and tooling review: the fix test fails without the fix; moving the list's load-error test to the fake had lost the check that an unlistable vault folder fails `Contents`, now a store test (`TestStore_Contents_FailsWhenTheVaultFolderCannotBeListed`); the taken-file table runs on the fake and on a real vault, so the fake can't drift there. Not covered, as before this change: "Saving…" and the disabled Save while a change runs
- [x] Documentation review: CHANGELOG wording, the [[Architecture Overview]], follow-up line in [[F41 Operations]], this note's links
- [x] Merged into `main` (2026-12-28)

## Related
- [[F41 Operations]]
- [[F51 Vault-wide changes]]
- [[F52 Main view]]
- [[F56 One format-upgrade report]]
- [[Roadmap]]
