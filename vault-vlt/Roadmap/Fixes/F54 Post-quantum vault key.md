---
id: F54
title: "Post-quantum vault key"
aliases:
  - F54
tags:
  - fix
severity: medium
status: in-progress
phase: 15
area: crypto
review_finding: "age's post-quantum notice (age-encryption.org/pq-warning)"
files:
  - internal/crypto/identity.go
  - internal/crypto/vault.go
  - internal/store/vault.go
  - internal/store/migrate.go
  - internal/crypto/identity_test.go
  - internal/crypto/vault_test.go
  - internal/store/pq_internal_test.go
  - internal/store/migrate_internal_test.go
  - internal/store/vault_test.go
  - README.md
  - DESIGN.md
  - GLOSSARY.md
  - CHANGELOG.md
depends_on:
  - F01
  - F26
  - F49
created: 2026-12-02
---

# F54: Post-quantum vault key

Implements [[ADR-003 Post-quantum vault key]]. Built on the branch `feat/pq-vault-key` for 0.4.0 and held there, unmerged and unpushed, until the user decides.

## Problem
- **Secrets were encrypted to an X25519 vault key** ([[ADR-001 Scrypt-wrapped X25519 identity]]). age's author now advises moving to post-quantum keys: a file encrypted to an X25519 key and copied today could be decrypted by a future quantum computer.
- **vlt's vaults are easy to copy**: on servers, shared folders and backups.
- **`vlt.age` was not affected**: it is wrapped with scrypt, a passphrase rather than a public key, which is already post-quantum.

## Fix
- **`crypto.Identity` holds either kind of key.** `GenerateIdentity` makes age's hybrid ML-KEM-768 + X25519 key (`age.GenerateHybridIdentity`, `AGE-SECRET-KEY-PQ-1…`). `ParseIdentity` also reads a legacy X25519 key, and `IsSecretKey` accepts both prefixes. `PostQuantum` says which kind a key is. `PublicKey` (`age1pq1…` or `age1…`) replaces `Recipient`, whose only outside use was telling two keys apart. Encrypting to a hybrid key writes one `mlkem768x25519` stanza.
- **Format 3** (`store.FormatVersion`). `vlt.json` records the format of the vault's key: 3 for a post-quantum key, 2 for an X25519 one not yet upgraded. A missing or stale marker is restored to match the key.
- **The upgrade (`Store.upgradeKey`, `migrate.go`).** `Open` calls it after taking the lock, for a vault opened with an X25519 key. It uses the format-1 migration's crash-safe steps, plus one:
  1. A new key, wrapped, is written exclusively to `vlt.migrating.age`. If another copy's is already there, this Store stays on the old key.
  2. The old key is written to `vlt.retired.age`, encrypted to the new key (`keepRetired`, `crypto.WrapIdentityToKey`), and kept for good.
  3. Every secret is re-encrypted from the old key to the new one.
  4. `vlt.age` is replaced, `vlt.json` written and `vlt.migrating.age` removed (`completeMigration`), unless another copy has removed it already.

  `migrateFile` reads an old secret with the old vault key (format 2), or with the passphrase (format 1, and only for files encrypted to one). It skips files already encrypted to the new key, and leaves alone any it can't read.
- **The kept key.** The Store holds it as `retired`, and `decrypt` uses it for any file with an `X25519` stanza. A copy of vlt that had the vault open before the upgrade still saves with the old key: an older version, or one opened while another held the lock (it writes no lock of its own, so the upgrader can't see it). Those secrets stay readable, and move to the new key when saved again. `CopyTo` copies `vlt.retired.age`, and a passphrase change doesn't touch it.
- **The upgrade waits while the vault is open elsewhere.** It starts only if the Store holds the lock (`holdsLock`), so that it doesn't overwrite another copy's edit with its rewrite of the same file. A vault open elsewhere, or whose lock couldn't be written, opens as format 2 and is upgraded at a later unlock.
- **Never a lockout.** An upgrade that can't rewrite a secret, or can't replace `vlt.age`, leaves the Store on the new key with the old one for reading, logs it, and leaves `vlt.migrating.age` for the next unlock to finish (`finishUpgrade`). Only a cancelled context fails `Open`, which closes the Store (zeroing both keys and releasing the lock). Until it is finished, `ChangePassphrase` and `CopyTo` refuse (`errMigrationUnfinished`), since finishing would write back the staged key under the old passphrase, and `vlt.age` reads only some secrets.
- **Resuming.** `resumeMigration` unwraps `vlt.migrating.age`. For a post-quantum key there, it takes the old key from `vlt.retired.age`, or, if the upgrade stopped before step 2, from `vlt.age` (`replacedKey`), and then keeps it. `vlt.age` holds one of these:
  - the X25519 key, before step 4;
  - the legacy sentinel, or nothing, for a format-1 migration;
  - the new key itself, after step 4 began.

  A different post-quantum key in `vlt.age` is an error rather than something to overwrite. An X25519 key in `vlt.migrating.age` is a format-1 migration an earlier vlt (0.1 to 0.3) began: it is finished as format 2, then upgraded. If the staged key won't unwrap with the passphrase, because an older copy changed it in `vlt.age`, `Open` unlocks with `vlt.age` instead.
- **Decision: upgrade on unlock, not on request.** The secrets that matter are in vaults that already exist. An upgrade the person must remember to ask for leaves them exposed.
- **Decision: keep the old key rather than fence out every old-key writer.** No check can see every copy that holds the old key (an older vlt can't be changed), and age can't encrypt one file to both kinds of key. Keeping the old key, protected by the new one, makes every such file readable whatever happens.

## Outcome
Three independent verifications of the first version:
- **Code.** The first version threw the old key away and failed the unlock on any error. Reproduced with tests: a copy opened "elsewhere" that saved after another copy upgraded the vault wrote secrets nothing could read; one group folder the upgrade couldn't write locked the vault for every version of vlt; and an older copy changing the passphrase mid-upgrade, followed by a crash, made neither passphrase work (reported as a wrong passphrase). The redesign above fixes all three. It also found that a slow resume could undo a later passphrase change (now `completeMigration` checks), and that a move retried after an upgrade was reported as "vault exists" (it is now a stale copy, since the kept key reads the old files).
- **Tests and tooling.** `make check`, `-race -count=5` clean. Ten mutations survived the branch's tests (the exclusive write of the staged key, `holdsLock` ignoring the token, `replacedKey`'s refusal of a different key, the order of step 4, the marker written for a key still X25519, `openWithoutKeyFile`'s format test, a missing `vlt.age` on resume); its scratch tests killed them and are now in `upgrade_internal_test.go`, adapted to the new design, with an upgrade over SFTP, nested vaults and junk files, cancel, and `ChangePassphrase` and `CopyTo` after an upgrade. `hasFormatMarker`, used only by tests, moved to a test file. Mutations that only drop a `Zero` call are not visible through the API and were left.
- **Documentation.** The lock-file history (every release has it), the size cost (about 1.5 KB per secret, the ML-KEM-768 encapsulation), format 3 in [[Scrypt Cost Model]], the upgrade in the state diagram, and failure wording.

## Acceptance criteria
- [x] New vaults: hybrid key, format 3, secrets with a single `mlkem768x25519` stanza (`TestCreate_MakesAPostQuantumFormat3Vault`, `TestEncrypt_UsesTheHybridPostQuantumRecipientOnly`)
- [x] A format-2 vault is upgraded on unlock: every secret readable and re-encrypted, `vlt.age` post-quantum, format 3, no leftover staging file; two scrypts once, then one per unlock
- [x] Not upgraded while open elsewhere, without the lock, or when another copy's upgrade began first (its staged key never overwritten); upgraded, with secrets saved meanwhile, at the next unlock
- [x] Secrets saved with the old key after the upgrade (a copy opened elsewhere, then *Open Anyway*) stay readable, across a passphrase change and a move, and move to the new key when saved
- [x] A secret that can't be rewritten, or a failed swap of `vlt.age`, still unlocks; the next unlock finishes; `ChangePassphrase` and `CopyTo` refuse meanwhile
- [x] Resumed after stopping in step 3 (without rewriting a secret already upgraded, and with the staged key), after step 4 began, with `vlt.age` missing, and after an older copy changed the passphrase (before and after the old key was kept)
- [x] A format-1 migration that an earlier vlt began is finished and upgraded; a format-1 vault migrates straight to format 3
- [x] A cancelled upgrade fails the unlock, leaves no lock, and the next unlock finishes it
- [x] A format-2 vault without `vlt.age` is still `ErrKeyMissing`; format 4 is refused
- [x] Mutation-checked: the lock check, the upgrade, the kept key (written, loaded, used, copied), the old key on resume, the fallback to `vlt.age`, finishing despite failures, the passphrase-change guard, step 4's check, the exclusive staged write, and the order of step 4 each fail a test when broken
- [x] `make check` passes
- [x] README, DESIGN, GLOSSARY, CHANGELOG, [[Storage Format]], [[Security Model]], [[Unlock Flow]], [[Architecture Overview]], [[ADR-003 Post-quantum vault key]]
- [x] Independent verification (code, tests and tooling, documentation); the redesign it led to has not been verified again
- [ ] Merged (held for the user's decision)

## Related
- [[ADR-003 Post-quantum vault key]]
- [[ADR-001 Scrypt-wrapped X25519 identity]]
- [[F01 Scrypt-wrapped identity]]
- [[F26 Vault lock file]]
- [[Roadmap]]
