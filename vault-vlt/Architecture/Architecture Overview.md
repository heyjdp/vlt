---
title: Architecture Overview
tags:
  - architecture
created: 2026-10-27
---

# Architecture Overview

vlt follows the layered layout from the project's `CLAUDE.md`: a thin Fyne interface layer over a storage layer over an age-based crypto layer. Package boundaries are enforced with `internal/`.

## Layers

```mermaid
graph TD
    subgraph Interface["Interface layer"]
        main["cmd/vlt/main.go<br/>config, logging, Fyne bootstrap"]
        ui["internal/ui<br/>App, opener, session, UnlockScreen, CreateScreen,<br/>SecretList, DetailView, FileOps, Settings, Theme"]
    end
    subgraph Domain["Domain + storage"]
        store["internal/store<br/>Create/Open/ChangePassphrase,<br/>migration, CRUD, copy"]
    end
    subgraph Infra["Infrastructure"]
        crypto["internal/crypto<br/>vault key (memguard), wrap/unwrap,<br/>Encrypt/Decrypt"]
        age[(filippo.io/age)]
        mg[(awnumar/memguard)]
        fs[(filesystem)]
    end

    main --> ui
    ui --> store
    store --> crypto
    store --> fs
    crypto --> age
    crypto --> mg
```

> [!success] Layering leak resolved
> `internal/ui` no longer imports `internal/crypto`. Since [[F01 Scrypt-wrapped identity]], the UI calls `store.Exists`/`Create`/`Open`/`ChangePassphrase`, and the store owns the vault key's lifecycle.

## Packages

| Package | Responsibility | Key files |
|---|---|---|
| `cmd/vlt` | Read env config, set up `slog`, create the Fyne app and window | `main.go` |
| `internal/crypto` | Generate the post-quantum vault key (and read a legacy X25519 one) and hold it in memguard; wrap/unwrap it with the passphrase (scrypt); encrypt and decrypt secrets to it, and read which kinds of key a file is encrypted to | `identity.go`, `vault.go` |
| `internal/store` | `Secret` JSON envelope, slugs and groups, which files are secrets (the layout walker; `SecretID`, `GroupID`), CRUD, vault create/open/change-passphrase, migration to format 3 (from format 1, and the format-2 key upgrade, with a key copy that undoes an older copy's write), atomic writes, copy; storage on local disk or an SSH server; the vault's lock file, held from `Open` to `Close` | `secret.go`, `layout.go`, `store.go`, `vault.go`, `keyset.go`, `migrate.go`, `atomic.go`, `fs.go`, `location.go`, `sshfs.go`, `lock.go` |
| `internal/totp` | One-time codes (RFC 6238) from a record's base32 secret or `otpauth://` link; standard library only | `totp.go` |
| `internal/update` | Ask GitHub for the latest release (one HTTPS GET, read only) and compare it with this build's `git describe` version | `update.go` |
| `internal/ui` | Opening a vault (location → unlock or create → session, holding the Waiting vault until the person answers), vault session (open store, auto-lock), screens, the main view (list, detail panel and file import/export, wired together for one session and wiped in one step on lock), the open vault's secrets (one secret change at a time, one reading of a taken file), background runner, operations with feedback (progress, one re-entry policy, confirmations, file choosers behind the `picker` seam), clipboard TTL, file import/export, error wording (every error shown in plain words, without package prefixes), a settings module (each setting's env rule, clamping and saving to Fyne preferences; the vault location proposed, then committed after an unlock, and the recent vaults), another vault from every start screen (a location box with a drop-down of the recent vaults), theme and shared styling | `app.go`, `mainview.go`, `opener.go`, `session.go`, `runner.go`, `operations.go`, `picker.go`, `errmsg.go`, `activity.go`, `clipboard.go`, `config.go`, `create.go`, `unlock.go`, `vaultpicker.go`, `secrets.go`, `detail.go`, `list.go`, `fileops.go`, `settings.go`, `style.go`, `theme.go`, `about.go`, `updates.go`, `totp.go`, `icon.png` |
| `internal/testutil` | Test identities and secret builders | `fixtures.go` |

## Lock state machine

```mermaid
stateDiagram-v2
    [*] --> Locked
    Locked --> Creating: no vault at path (create screen)
    Creating --> Creating: mismatch / too short
    Creating --> Creating: Open Existing Vault… on a folder without a vault
    Creating --> Locked: Open Existing Vault… on a folder with a vault
    Creating --> Locked: another vault opened from the location box, vault there
    Locked --> Locked: another vault opened from the location box, vault there
    Locked --> Creating: another vault opened from the location box, no vault there
    Creating --> Unlocked: confirmed, vault created
    Locked --> Unlocking: passphrase submitted
    Unlocking --> Locked: wrong passphrase / I/O error
    Unlocking --> Unlocked: vault key unwrapped (or migrated), lock taken (failure logged), format-2 key upgraded, or an undone upgrade put back, if the lock is held (failure logged)
    Unlocking --> Asking: vlt.lock held by another copy
    Creating --> Asking: vlt.lock held by another copy
    Asking --> Unlocked: Open Anyway
    Asking --> Locked: Cancel / no answer within the auto-lock timeout
    Unlocked --> Locked: Lock button
    Unlocked --> Locked: auto-lock timer fires
    Unlocked --> Locked: passphrase changed / vault moved / switched
    Unlocked --> Unlocked: user input resets timer
```

Widget input (entries, buttons, list selection, sliders), unfocused key presses and dialog answers reset the timer. A warning shows 30 s before locking when the timeout is 60 s or more. While the vault is moved or its passphrase changed, the auto-lock waits (no warning) for up to an hour without input, then counts down in full; *Lock* still locks at once. Locking zeroes the key at once; the lock file is released in the background ([[F45 Lock without freezing]]). The store owns the lock file from `Open` to `Close`, and a takeover (*Open Anyway*) and `Close` never overlap ([[F49 Store owns its lock file]]). Locked, Creating, Unlocking and Asking belong to the opener: it reports one outcome per attempt, holds the Waiting vault while Asking (letting it go on *Cancel*, the timeout, a replaced screen or quitting), and hands the vault to the session only on Unlocked ([[F50 Opening a vault]]). Unlocked shows the main view; locking wipes it in one step (operations ended, a pending export wiped, the one-time code stopped, forms blanked, loaded secrets emptied) and drops it ([[F52 Main view]]). See [[F07 Inactivity-based auto-lock]] and [[F44 Auto-lock during long operations]].

## Dependencies

| Module | Purpose | CGO |
|---|---|---|
| `filippo.io/age` v1.3.1 | File encryption | no |
| `fyne.io/fyne/v2` v2.7.3 | GUI | **yes** (desktop driver uses go-gl/glfw) |
| `github.com/awnumar/memguard` v0.23.0 | Locked memory buffers | no |
| `github.com/pkg/sftp` v1.13.12 | SFTP client for vaults on a server, over the system `ssh` | no |

Because Fyne's desktop driver needs CGO, CI builds natively on Linux, macOS and Windows runners with cgo enabled ([[F12 Fix CI pipeline]]).

## Related
- [[Unlock Flow]]
- [[Storage Format]]
- [[Security Model]]
