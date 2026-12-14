---
title: Unlock Flow
tags:
  - architecture
  - crypto
created: 2026-10-27
---

# Unlock Flow

## Current flow (after F10)

Opening a vault goes through one module, the `opener` (`internal/ui/opener.go`, [[F50 Opening a vault]]); `App` only maps what it reports to screens. `App.showUnlockScreen` asks the opener to `Look` at the location (`store.Exists`) and shows either the unlock screen or the create-vault screen. The passphrase entry is cleared as soon as it's read, and the passphrase is used once to unwrap `vlt.age` and then dropped. The opener's `Unlock` (existing vault) and `Create` (new vault) share one path: they run in the background via `runner.background` with the screen busy, return through `fyne.Do`, and report one outcome: the session has begun, the vault is waiting because it is open elsewhere, or why it did not open (wrong passphrase, vault gone, leftovers only, key file missing, another error). Whenever `App` replaces the screen, or vlt quits, it calls `Abandon`: a result still to come for the old screen is dropped, and a store opened or created meanwhile is let go.

For a vault on a server, `Exists` and `Open` each connect over the system ssh; the store keeps the connection until it is closed. `Open` and `Create` take `vlt.lock` before returning the store; if another copy of vlt holds it, the store says so (`OpenElsewhere`), the opened store becomes the Waiting vault, held by the opener; a dialog says who and since when, and *Open Anyway* takes the lock over (`TakeOver`) and only then begins the session, while *Cancel* lets the store go ([[F26 Vault lock file]], [[F27 Server vaults in the UI]], [[F49 Store owns its lock file]]). If the `Exists` check cannot reach the server, an error screen shows *Retry* and, unless `VLT_VAULT_DIR` sets the location or it already is the default, *Use the Vault on This Computer*. A server error while unlocking is shown on the unlock screen. An unanswered "Vault Already Open" question lets the Waiting vault go after the auto-lock timeout (its key zeroed at once, on the timer's goroutine), and so does quitting; every store the opener lets go is closed through the session, off the main goroutine, and quitting waits a bounded time for its release.

The create screen also offers *Use a Vault on a Server…* and *Open Existing Vault…* (unless `VLT_VAULT_DIR` sets the location). A server location is used as entered: its unlock screen if a vault is there, otherwise the create screen for it. For *Open Existing Vault…*, the opener checks the chosen folder with `store.Exists` in the background (`CheckFolder`). A folder without a vault is refused with an error. Otherwise the app switches to that folder and shows its unlock screen, and the location is saved only after the vault unlocks.

Every start screen (unlock, create, error) can open another vault, unless `VLT_VAULT_DIR` sets the location (`vaultPicker`, `internal/ui/vaultpicker.go`, [[F55 Open another vault from the start screens]]): a location box for a folder or `user@host:/path`, with *Open* (or Enter). The box is empty and labelled "Open another vault" on the unlock and create screens, and labelled "Vault location", holding the location that failed, on the error screen, so a server whose address changed is corrected there. On the unlock and error screens a folder button fills it; the create screen's *Open Existing Vault…* browses already. With recent vaults, the box has a drop-down of them; choosing one only fills the box. A typed folder must be a full path (`~` is the home folder) and is cleaned. A location opened from the box is proposed (`App.useVault`) and goes through `Look` like the saved one: its unlock screen, the create screen for it, or the error screen. `CommitVault`, after an unlock or create, saves it and puts it first among the recent vaults; the drop-down offers the last three others.

```mermaid
sequenceDiagram
    autonumber
    actor User
    participant A as App (UI thread)
    participant O as opener
    participant S as store
    A->>O: Look(dir)
    O-)S: Exists(dir)? (background)
    alt no vault
        opt Open Existing Vault…
            User->>A: folder
            A->>O: CheckFolder(folder)
            O-)S: Exists(folder)? (background)
            Note over A: vault found → unlock screen for that folder
        end
        User->>A: passphrase ×2 (create screen, ≥12 chars, must match)
        A->>O: Create(dir, passphrase)
        O-)S: Create (background)
        S->>S: Create: new post-quantum key, wrap (scrypt), take vlt.lock
    else vault exists
        User->>A: passphrase
        A->>O: Unlock(dir, passphrase)
        O-)S: Open (background)
        S->>S: Open: unwrap vlt.age (1× scrypt)
        opt vlt.age refuses the passphrase, vlt.keycopy.age there and different from vlt.age
            S->>S: try vlt.keycopy.age (1× scrypt): the passphrase from before an older copy changed it, or of a passphrase change cut short
        end
        opt X25519 key in vlt.age, vlt.keycopy.age there (an older copy put the old key back)
            S->>S: unwrap vlt.keycopy.age (1× scrypt): read with both keys, or report the upgrade undone
        end
        opt format-1 vault
            S->>S: migrate (1× scrypt per secret, once)
        end
        S->>S: take vlt.lock
        S->>S: remove a stale claim (vlt.migrating.age), lock or not
        opt format-2 vault (X25519 key), lock taken, no format-1 migration in this unlock
            S->>S: claim: wrap a post-quantum key (1× scrypt, once) to vlt.migrating.age, then keep a copy of the new key (vlt.keycopy.age), then the old key (vlt.retired.age)
            S->>S: commit: replace vlt.age with the new key
            S->>S: vlt.json rewrite=true, remove claim
        end
        opt old key put back by an older copy, lock taken, vlt.age unchanged since unlock
            S->>S: write the new key back to vlt.age
        end
        opt secrets left to rewrite, lock taken
            S->>S: re-encrypt secrets on the old key, clear rewrite
        end
    end
    alt vlt.lock held by another copy (OpenElsewhere)
        O->>A: waiting (holder); opener holds the Waiting vault
        A->>User: Vault Already Open: Open Anyway / Cancel
        A->>O: OpenAnyway
        O-)S: TakeOver (background)
        O->>A: opened (session begun)
    else not open elsewhere
        O->>A: opened (session begun)
    end
    A-)S: Contents(session ctx), background
    loop each of n files
        S->>S: ML-KEM-768 + X25519 decrypt (µs)
    end
    S--)A: fyne.Do(update list)
```

Since [[F01 Scrypt-wrapped identity]], unlock costs exactly one scrypt (measured by `TestOpen_RunsExactlyOneScrypt`), and listing is fast. See [[Scrypt Cost Model]]. Upgrading a format-2 vault to a post-quantum key costs one more scrypt, once, and waits while the vault is open elsewhere, and after a format-1 migration (until the next unlock). It commits the new key before rewriting any secret, so an upgrade that stops or fails leaves every secret readable; a later unlock that holds the lock upgrades again or finishes the rewrite. Only a cancelled unlock fails. A copy of the new key is kept for good in `vlt.keycopy.age`, which older vlt never writes. An older copy of vlt that puts the old key back in `vlt.age` is undone, with the same passphrase, by the next unlock that holds the lock, which also finishes an upgrade abandoned after writing its key copy (an upgrade abandoned because another copy changed the passphrase first removes its key copy instead) and writes `vlt.retired.age` again if it is missing or damaged; a key copy that holds no key is replaced by the next upgrade; if it also changed the passphrase, the vault opens with the new passphrase and reports the upgrade undone, and unlocking with the passphrase from before reads everything; that unlock can't open `vlt.age`, so it saves nothing until the upgrade is back, and puts it back only if no X25519 secret's header is for other keys only (otherwise `vlt.age` may hold another key: the upgrade is reported undone and the dialog names the file; a file no key can read doesn't block it, and a check that can't be made is retried at a later unlock). Without `vlt.retired.age`, that recovery reads only the new key's secrets, refuses saves, reports the upgrade undone and leaves `vlt.age` alone, the only file then holding the old key. The same path finishes a passphrase change cut short between `vlt.keycopy.age` and `vlt.age`, with the new passphrase. An unreadable `vlt.keycopy.age` is logged and doesn't stop the unlock. A normal unlock still costs one scrypt, and so does a wrong passphrase while the key copy is the same file as `vlt.age`; an unlock that finds the old key put back, and a recovery, cost two ([[F54 Post-quantum vault key]]).

> [!success] Off the UI thread since F10
> The unlock and create screens show a progress bar while scrypt runs. After unlock, all vault work uses a runner bound to the session context, so locking cancels it and drops late results. See [[F10 Keep vault IO off the UI goroutine]].

## Related
- [[ADR-001 Scrypt-wrapped X25519 identity]]
- [[ADR-003 Post-quantum vault key]]
- [[F04 Confirm passphrase on vault creation]]
- [[F10 Keep vault IO off the UI goroutine]]
- [[F50 Opening a vault]]
