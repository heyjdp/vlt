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
age's author published a notice ([age-encryption.org/pq-warning](https://age-encryption.org/pq-warning)) asking users to move from X25519 keys (`AGE-SECRET-KEY-1…`) to age's hybrid post-quantum keys (`AGE-SECRET-KEY-PQ-1…`, ML-KEM-768 + X25519), and to re-encrypt files. The reason given is newer estimates of when a quantum computer could break X25519. A file encrypted to an X25519 key and copied today could then be decrypted later ("harvest now, decrypt later"). age v1.4.0's command-line tool warns about X25519 keys, and age says a later version will refuse to encrypt to them; the Go library (vlt uses v1.3.2, which already has the hybrid keys) changes no behaviour.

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
| C. Wait | No work | age says its tool will refuse X25519 keys later; the files being copied now are what the attack needs |
| D. Pure ML-KEM | — | age offers only the hybrid, and the hybrid loses nothing if ML-KEM falls |

## Decision
**Option A.**
- New vaults get a hybrid key (`age.GenerateHybridIdentity`). `vlt.json` records **format 3**.
- A format-2 vault is upgraded on unlock, **committing the new key first**. The upgrade claims the vault by writing the new key, wrapped, to `vlt.migrating.age` (exclusively), checks that `vlt.age` is still the file the unlock read, keeps the old key in `vlt.retired.age` (and the new one in `vlt.unconfirmed.age`, below), checks all of them once more, and replaces `vlt.age`: the one commit. Then it writes `vlt.json` (format 3, `"rewrite": true`, and the time of the commit), removes the claim, re-encrypts each secret still on the old key, and clears the flag. No secret is encrypted to the new key before the commit, so an upgrade that stops or fails leaves a format-2 vault: the next unlock removes the stale claim, and a later one that holds the lock upgrades again. Format-1 vaults migrate straight to format 3, as before.
- **The old key is kept for good**, in `vlt.retired.age`, encrypted to the new key. The vault can't stop receiving files encrypted to the old key: a copy of vlt that had the vault open before the upgrade still holds it and saves with it, and the lock can't see every such copy (one opened while another held the lock writes no lock of its own; older versions know nothing of upgrades). vlt reads those files with the retired key, and moves each to the new key when it is saved again. Keeping it adds no exposure: it is encrypted to the new key, and the files it reads are encrypted to the old key whether or not it is kept.
- **An upgrade never stops the vault opening.** Before the commit every secret is on the old key, which `vlt.age` still holds; after it the retired key reads what the rewrite hasn't reached. A rewrite that fails (a folder it may not write, a server that refuses) is tried again at a later unlock. Only a cancelled unlock fails. In the copy that upgrades, *Change Passphrase* and *Move Vault* work at every point; a passphrase change removes a leftover claim, which holds the key under the old passphrase. A copy that already had the vault open when another upgraded it (an older version, or one opened with *Open Anyway*) can't change the passphrase until it unlocks again.
- **`Open` always reads the vault key from `vlt.age`.** `vlt.migrating.age` only resumes a format-1 migration; an upgrade is never resumed from it.
- **The upgrade, and the rewrite, run only once `Open` holds the vault's lock**, so that a rewrite doesn't overwrite an edit another copy is saving to the same file, and two copies don't upgrade at once. While the vault is open elsewhere, or its lock can't be taken, it waits for a later unlock. The checks before the commit cover a lock that misleads (two computers with the same name).
- **Guards against older copies writing `vlt.age`** (vlt 0.1 to 0.3, which know nothing of upgrades): no upgrade in the `Open` that resumed or finished a format-1 migration, which waits for the next unlock, since an older copy may be finishing the same migration unlocked; `ChangePassphrase` re-reads `vlt.age` just before replacing it and refuses, unchanged, if another copy changed it meanwhile; and a stale claim is removed on every `Open` that reads a key from `vlt.age`, with or without the lock, so older vlt isn't kept out of the vault by one.
- **The new key stays recoverable until a later unlock confirms it.** An older copy already in the middle of writing `vlt.age` when the upgrade commits (finishing a format-1 migration that spans two of this version's unlocks, or changing the passphrase without holding the lock) can still put its X25519 key back after the commit, which no check before the commit can see. So the upgrade also writes the new key, wrapped to the passphrase as in `vlt.age`, to `vlt.unconfirmed.age` (exclusively, when it keeps the retired key, before the commit), and records the time of the commit in `vlt.json` (`"upgraded"`). A later unlock that holds the lock, at least an hour after the commit by that computer's clock, finds the post-quantum key still in `vlt.age` and removes the file. Until then, an unlock that finds an X25519 key in `vlt.age` with `vlt.unconfirmed.age` beside it:
  - with the same passphrase, and the X25519 key being the one the upgrade retired, reads with both keys and, once it holds the lock, writes the new key back to `vlt.age`. Without the lock it saves with the key in `vlt.age`, which the copy holding the lock may be using, and refuses *Change Passphrase*. This also finishes an upgrade that stopped after keeping its keys and before its commit, with the key it kept;
  - when the older copy also changed the passphrase, opens with the passphrase `vlt.age` now takes, reads what is still on the old key, and says that secrets saved since the upgrade can't be read with it; it refuses *Change Passphrase*, upgrades nothing and leaves `vlt.unconfirmed.age` alone. Unlocking with the passphrase from before that change, which `vlt.age` refuses, opens `vlt.unconfirmed.age`: everything is readable, and the vault goes back to that passphrase with the new key.

  A passphrase change rewraps `vlt.unconfirmed.age` with `vlt.age`, so the old passphrase opens neither; *Move Vault* copies it; and a folder holding it is a vault.
- `crypto.Identity` reads both kinds of key, so vlt can still open a format-2 vault to upgrade it.

This is the fourth version of the decision. The first failed the unlock on any error and discarded the old key; the code review of [[F54 Post-quantum vault key]] showed that this lost, for good, what a copy that opened the vault "elsewhere" saved after another copy upgraded it, and that one file the upgrade couldn't write locked the vault for every version of vlt. The second kept the old key, but rewrote secrets before replacing `vlt.age` and resumed an interrupted upgrade from `vlt.migrating.age`; the second round of reviews found that a second upgrade could replace a finished one and lose its key, that an older copy's passphrase change or a damaged `vlt.retired.age` could keep the vault from opening, and that a resume rewrote secrets without the lock. The third commits first, as above; the third round of reviews reproduced, with v0.3.0's code, an older copy finishing a format-1 migration that wrote its key back after the commit, which the guards above address. That left one risk, an older copy already writing `vlt.age` during the commit, for which the third version only advised quitting older copies first. The fourth keeps the new key in `vlt.unconfirmed.age` until a later unlock confirms it, as above, so that such a write can be undone; the user chose this over the advice alone.

## Consequences
- An upgrade costs one more scrypt (wrapping the new key, once for both `vlt.age` and `vlt.unconfirmed.age`) and a rewrite of every secret, once. Unlocking a format-3 vault still costs one scrypt; reading the retired key needs none. While `vlt.unconfirmed.age` is there, a wrong passphrase costs two (it is tried on that file too), and so does an unlock that finds the old key put back, or recovers with the passphrase from before.
- A damaged `vlt.retired.age` is logged and doesn't stop the unlock; only files still on the old key can't be read.
- A secret an older copy saves after the upgrade stays encrypted to the old key, exposed as before, until it is saved again with this version. vlt doesn't look for such files on each unlock.
- vlt 0.3 and earlier refuse a format-3 vault ("vault format is newer than this version of vlt supports"). While an upgrade's claim is there (from the claim to the removal of step 5, or after an upgrade stopped, until this version unlocks the vault again), they find the post-quantum key in `vlt.migrating.age`, fail to open the vault, and write nothing. An older copy that had the vault open before the upgrade can't change the passphrase after it (it can't read the post-quantum key), and goes on saving with the old key; those files stay readable.
- **An older copy writing `vlt.age` during the commit can be undone.** The unlock that would confirm the upgrade finds the old key instead and puts the new one back. If that copy also changed the passphrase, the secrets saved since the upgrade need the passphrase from before that change, and unlocking with it returns the vault to it. The hour is measured from the commit time recorded by the computer that upgraded to the clock of the computer unlocking, so clocks set far apart shorten or lengthen it; the older copy's write comes within seconds of the commit. An unlock that finds an X25519 key other than the one the upgrade retired leaves the upgrade alone and reports it undone.
- Quitting older copies of vlt, on every computer that uses the vault, before unlocking it with this version is still good practice: it avoids the recovery above, and an older copy goes on saving with the old key. It is no longer the only safeguard.
- Copies of a vault taken before its upgrade stay readable to a future quantum attacker; only changing the secrets themselves helps with those.
- A move to another folder that vlt 0.3 left unfinished can't be finished after the upgrade, since its files no longer match the vault's; vlt reports it as a copy the vault has changed since, to be deleted before moving again.
- An older copy of vlt that moves the vault after it was upgraded doesn't know to copy `vlt.retired.age` or `vlt.unconfirmed.age`, so at the new location files still encrypted to the old key can't be read, and vlt says to copy `vlt.retired.age` over; the original is untouched.
- Builds from before 0.1.0 took no lock, so the upgrade can't see them. Every release of vlt has the lock file, so no such copy should exist.

## Related
- [[ADR-001 Scrypt-wrapped X25519 identity]]
- [[F54 Post-quantum vault key]]
- [[Storage Format]]
- [[Security Model]]
