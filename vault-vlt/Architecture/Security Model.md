---
title: Security Model
tags:
  - architecture
  - security
created: 2026-10-27
---

# Security Model

## Assets and threats

| Asset | Threat | Current mitigation | Gap |
|---|---|---|---|
| Vault files at rest | Offline brute force | age scrypt, $N=2^{18}$ | Depends on passphrase strength ([[Passphrase Strength]]) |
| Vault files copied today | A future quantum computer ("harvest now, decrypt later") | Secrets encrypted to a hybrid ML-KEM-768 + X25519 vault key; `vlt.age` wrapped with scrypt, already post-quantum ([[F54 Post-quantum vault key]]) | Holds as long as ML-KEM-768 does. Copies of a format-2 vault taken before its upgrade stay exposed to such an attacker; a format-2 vault open elsewhere is upgraded only at a later unlock; a secret an older copy saves after the upgrade, or one the upgrade hasn't rewritten yet, is encrypted to the old key (kept, encrypted to the new one, so it stays readable) until saved or rewritten |
| Vault key in RAM | Memory dump, swap, core file | Encoded key in `memguard.LockedBuffer` | Parsed key and string copies on the Go heap (below) |
| Passphrase in RAM | Same | Entries cleared on read; used only to unwrap `vlt.age`, then dropped ([[F11 Memory hygiene and honest docs]]) | Go strings reachable until GC |
| Decrypted secrets in RAM | Same | Emptied and dereferenced on lock; byte buffers vlt owns zeroed ([[F11 Memory hygiene and honest docs]]) | Strings on the heap until GC, not overwritten; library-internal copies |
| Clipboard | Other apps, clipboard history | TTL clear of vlt's own value; cleared on lock ([[F08 Correct clipboard clearing]]) | OS clipboard history or managers may keep a copy |
| Exported file | Other users of the computer | Written to a new 0600 file renamed into place, so an earlier handle or a planted symlink never sees it ([[F36 Private exports]]) | A plaintext copy outside the vault, kept until the user deletes it. Windows, and drives without Unix modes (FAT, exFAT, SMB), rely on the folder's permissions. The save dialog itself empties a symlink's target before vlt writes. Written in place (0600) in a folder the user can't add files to, where a handle opened earlier is not revoked. A crash mid-export can leave a 0600 `.vlt-export-*` temp file |
| Unattended session | Shoulder surfing | Auto-lock on real inactivity, with a 30 s warning ([[F07 Inactivity-based auto-lock]]) | Scrolling and pointer movement don't count as activity. While the vault is moved or its passphrase changed the auto-lock waits (no warning), up to an hour without input; *Lock* and quitting still lock at once ([[F44 Auto-lock during long operations]]) |
| Vault on a server | Server operator, network | Secrets and the vault key are age-encrypted before they are sent; OpenSSH authenticates the host (`known_hosts`, batch mode) and encrypts the transport ([[ADR-002 Vaults on a server over the system ssh]]) | The server sees names, sizes, times, `vlt.json` and `vlt.lock` (plain text); can guess passphrases offline against `vlt.age`; can delete files or roll any file back undetected, but not alter a file or swap two undetected ([[F34 Tampered vault files]]). A user ssh config with `StrictHostKeyChecking accept-new` accepts new host keys |
| Costly key derivation | Whoever can write `vlt.age` (server, shared folder) | Work factor above 2^20 refused before deriving ([[F43 Scrypt work factor cap]]) | A factor up to 2^20 is accepted: 1 GiB and a few seconds per unlock |
| TOTP secrets | Vault compromise | Stored encrypted like every field ([[F32 TOTP codes]]); a copied code is cleared like any secret | Kept with the password under one passphrase: whoever unlocks the vault has both factors |
| Update check | Network observer, GitHub | Off unless asked for or turned on; one HTTPS GET; nothing downloaded or run; the link is built from a tag that must be `vX.Y.Z`; redirects only to `api.github.com` ([[F29 Check for updates]]) | GitHub and the network learn the user's IP address and that they run vlt |
| Two copies editing one vault | Lost edit | `vlt.lock` warns before a second unlock ([[F26 Vault lock file]]); creates never overwrite | Same-secret edits are last-writer-wins; two computers with the same host name count as one; a lock that can't be read (a connection that stays down, a disk error) is skipped, and the vault opens without a warning ([[F37 Lock read errors]]) |
| Vault integrity | Crash mid-write, partial re-encrypt | Per-file atomic writes ([[F02 Atomic file writes]]); passphrase change rewrites one file and migration is resumable ([[F01 Scrypt-wrapped identity]]); the format-2 upgrade has one commit, before which no secret is encrypted to the new key, and keeps a copy of the new key for good in `vlt.keycopy.age`, which older vlt never writes, so the secrets saved since can be recovered if an older copy writes the old key back into `vlt.age` ([[F54 Post-quantum vault key]]) | Concurrent writers other than migration are not coordinated; if that older copy also changed the passphrase, the secrets saved since the upgrade need the passphrase from before that change, and unlocking with it returns the vault to it; a passphrase change made with this version that can neither move `vlt.keycopy.age` to the new passphrase nor remove it is refused, unchanged, so the old passphrase never keeps opening it, but a passphrase change made by an older copy leaves the key copy under the passphrase from before, which then still opens the vault's keys; an older copy's write landing between an unlock's check of `vlt.age` and its write of the new key is overwritten, losing no secret but replacing a passphrase that copy set; a passphrase change whose confirmation was lost may or may not have taken effect: vlt says so and suggests trying both passphrases ([[F51 Vault-wide changes]]) |
| Tampered or swapped file | Hostile server, shared folder, bad disk | age authenticates each file; a secret must be stored at the path its name and group give, and must have a name and a known type ([[F34 Tampered vault files]]) | The list leaves such a file out, and counts it under the list with its path in *Details…* ([[F38 Secret list errors]]) |

## Where key material lives (after F01)

```mermaid
flowchart TB
    E["widget.Entry.Text<br/>(cleared on read)"] -->|"onUnlock / onCreate"| P["passphrase string"]
    P -->|"1× scrypt"| U["decrypted vlt.age<br/>[]byte secret key"]
    U -->|"moved, source wiped"| LB["memguard LockedBuffer ✅"]
    LB -->|"string(buf.Bytes())"| S2["string copy<br/>(parse, once)"]
    S2 --> X["age.HybridIdentity<br/>(X25519Identity until upgraded)<br/>parsed key on Go heap"]

    style LB fill:#2e7d32,color:#fff
    style E fill:#c62828,color:#fff
    style X fill:#c62828,color:#fff
```

The passphrase is no longer held for the session. It is used once to unwrap `vlt.age` and then dropped. The long-lived secret is the vault key. Its encoded form is in the green buffer, but age's parsed identity (`HybridIdentity`, or `X25519Identity` for a vault not yet upgraded) and one transient string copy sit on the Go heap. `Identity.Zero()` destroys the buffer and drops the pointer, but it cannot wipe the heap copy. After an upgrade the Store also holds the retired X25519 key, read from `vlt.retired.age`, in the same way, and, while an older copy has put that key back in `vlt.age`, the upgrade's key from `vlt.keycopy.age`; `ZeroKey` and `Close` zero them with the vault key. It never waits for a passphrase change: the scrypt derivation runs without the identity's mutex, so a lock mid-change zeroes the key at once and the change is reported as not changed. Nor does a lock wait for the vault's storage: the key is zeroed first, and the lock file is released afterwards in the background ([[F45 Lock without freezing]]).

## Realistic goal

Perfect memory hygiene isn't achievable in Go with a GUI toolkit that hands back `string`s. A reasonable target:

1. ✅ Clear the unlock entry right after reading it (F11).
2. ✅ On lock, empty and drop every reference to decrypted secrets (F11). The clipboard is cleared on lock (F08).
3. ✅ Done in [[F01 Scrypt-wrapped identity]]: the long-lived secret is the vault key, and the passphrase is used only to unwrap it. The key is post-quantum since [[F54 Post-quantum vault key]].
4. ✅ Document the remaining limits plainly (F11).

## Related
- [[Architecture Overview]]
- [[2026-10-27 Code Review]]
