---
title: "ADR-003: Post-quantum vault key"
tags:
  - decision
  - crypto
status: proposed
date: 2026-12-02
supersedes:
aliases:
  - ADR-003
---

# ADR-003: Post-quantum vault key

## Status
**Proposed.** Built by [[F54 Post-quantum vault key]] on the branch `feat/pq-vault-key`, for 0.4.0. It is held there, not merged, until the user decides: the prompt was age's notice rather than an advisory, and the user wants to see how the claims about quantum computers settle first.

It changes the key type that [[ADR-001 Scrypt-wrapped X25519 identity]] chose. ADR-001's design (one random vault key, wrapped to the passphrase with scrypt, one scrypt per unlock) is unchanged.

## Context
age's author published a notice ([age-encryption.org/pq-warning](https://age-encryption.org/pq-warning)) asking users to move from X25519 keys (`AGE-SECRET-KEY-1…`) to age's hybrid post-quantum keys (`AGE-SECRET-KEY-PQ-1…`, ML-KEM-768 + X25519), and to re-encrypt files. The reason given is newer estimates of when a quantum computer could break X25519. A file encrypted to an X25519 key and copied today could then be decrypted later ("harvest now, decrypt later"). age v1.4.0's command-line tool warns about X25519 keys and will later refuse to encrypt to them; the Go library (vlt uses v1.3.2, which already has the hybrid keys) changes no behaviour.

For vlt:
- **`vlt.age` is not affected.** It is encrypted to the passphrase with scrypt, which the notice says is already post-quantum.
- **Secret files are.** Each is encrypted to the vault key, an X25519 key since [[ADR-001 Scrypt-wrapped X25519 identity|ADR-001]].
- **vlt's use is the case the notice is about.** Vaults live on servers, shared folders and backups ([[ADR-002 Vaults on a server over the system ssh]]), where copies are easy to take, and they hold long-lived secrets.
- **One thing narrows it today, not by design.** vlt never writes the vault's public key, and an X25519 file holds only an ephemeral share; age mixes the recipient's public key into the key derivation, so an attacker with only the files would need it too. Nothing promises this, and a feature that exposed the public key (sharing a vault) would end it.

## Options
| Option | Pros | Cons |
|---|---|---|
| **A. Hybrid ML-KEM-768 + X25519 vault key; upgrade old vaults on unlock** | age's own recommended key; holds as long as either half holds; the library already has it; the migration machinery exists (format 1 → 2) | Every secret rewritten once per vault; vlt 0.3 can't open an upgraded vault; about 1.5 KB more per secret file (the ML-KEM-768 encapsulation) |
| B. Hybrid key for new vaults only | No migration | Existing vaults stay exposed, the case that matters most |
| C. Wait | No work | age's tool will refuse X25519 keys later; the files being copied now are what the attack needs |
| D. Pure ML-KEM | — | age offers only the hybrid, and the hybrid loses nothing if ML-KEM falls |

## Decision
**Option A.**
- New vaults get a hybrid key (`age.GenerateHybridIdentity`). `vlt.json` records **format 3**.
- A format-2 vault is upgraded on unlock with the format-1 migration's steps: the new key is wrapped into `vlt.migrating.age` (exclusively), each secret is re-encrypted from the old key to the new one (resumable, one atomic write per file), then `vlt.age` and `vlt.json` are replaced. Format-1 vaults migrate straight to format 3.
- **The upgrade runs only once `Open` holds the vault's lock.** A copy of vlt that already has the vault open holds the X25519 key, and would go on saving secrets encrypted to it that nothing could read once the upgrade replaced it. While the vault is open elsewhere, or its lock can't be taken, the upgrade waits for a later unlock.
- **A failed upgrade fails the unlock** (half the secrets need the new key), releases the lock, and the next unlock resumes it.
- `crypto.Identity` reads both kinds of key, so vlt can still open a format-2 vault to upgrade it.

## Consequences
- An upgrade costs one more scrypt (wrapping the new key) and a rewrite of every secret, once. A resumed migration reads `vlt.age` as well as `vlt.migrating.age` (two scrypts) to find the key being replaced. Unlocking a format-3 vault still costs one scrypt.
- vlt 0.3 and earlier refuse a format-3 vault as newer than they support. During an interrupted upgrade they fail to read the post-quantum key in `vlt.migrating.age`, and change nothing.
- Copies of a vault taken before its upgrade stay readable to a future quantum attacker; only changing the secrets themselves helps with those.
- A move to another folder that vlt 0.3 left unfinished can't be finished after the upgrade (its files are encrypted to the old key); the folder has to be deleted and the move repeated.
- Builds from before 0.1.0 took no lock, so the upgrade can't see them. Every release of vlt has the lock file, so no such copy should exist.

## Related
- [[ADR-001 Scrypt-wrapped X25519 identity]]
- [[F54 Post-quantum vault key]]
- [[Storage Format]]
- [[Security Model]]
