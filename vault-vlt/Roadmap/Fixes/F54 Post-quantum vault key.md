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
- **The upgrade (`Store.upgradeKey`, `migrate.go`).** `Open` calls it after taking the lock, for a vault opened with an X25519 key. It uses the format-1 migration's crash-safe steps:
  1. A new key, wrapped, is written exclusively to `vlt.migrating.age`.
  2. Every secret is re-encrypted from the old key to the new one.
  3. `vlt.age` is replaced.
  4. `vlt.json` is written and `vlt.migrating.age` removed.

  `migrateFile` now reads an old secret with the old vault key (format 2), or with the passphrase (format 1). It skips files already encrypted to the new key, and leaves alone any it can't read.
- **The upgrade waits while the vault is open elsewhere.** It runs only if the Store holds the lock (`holdsLock`). Another copy of vlt with the vault open holds the X25519 key and would go on saving secrets to it, unreadable once the key was replaced. A vault open elsewhere, or whose lock couldn't be written, opens as format 2 and is upgraded at a later unlock.
- **Resuming.** `resumeMigration` unwraps `vlt.migrating.age`. For a post-quantum key there, it also reads `vlt.age` (`replacedKey`) to find what is being replaced:
  - the X25519 key, while the upgrade is still in step 2;
  - the legacy sentinel, for a format-1 migration;
  - the new key itself, after step 3.

  A different post-quantum key in `vlt.age` is an error rather than something to overwrite. An X25519 key in `vlt.migrating.age` is a format-1 migration an earlier vlt (0.1 to 0.3) began: it is finished as format 2, then upgraded.
- **Failure.** An upgrade that fails part-way fails `Open`, which closes the Store (zeroing both keys and releasing the lock). The next unlock resumes it.
- **Decision: upgrade on unlock, not on request.** The secrets that matter are in vaults that already exist. An upgrade the person must remember to ask for leaves them exposed.
- **Decision: fail the unlock rather than open half-upgraded.** Neither key alone reads every secret mid-upgrade.

## Acceptance criteria
- [x] New vaults: hybrid key, format 3, secrets with a single `mlkem768x25519` stanza (`TestCreate_MakesAPostQuantumFormat3Vault`, `TestEncrypt_UsesTheHybridPostQuantumRecipientOnly`)
- [x] A format-2 vault is upgraded on unlock: every secret readable and re-encrypted, `vlt.age` post-quantum, format 3, no leftover staging file; two scrypts once, then one per unlock
- [x] Not upgraded while open elsewhere; upgraded, with secrets saved meanwhile, at the next unlock
- [x] Resumed after stopping in step 2 (without rewriting a secret already upgraded, and with the staged key) and after step 3
- [x] A format-1 migration that an earlier vlt began is finished and upgraded; a format-1 vault migrates straight to format 3
- [x] A failed upgrade fails the unlock, leaves no lock, and the next unlock finishes it
- [x] A format-2 vault without `vlt.age` is still `ErrKeyMissing`; format 4 is refused
- [x] Mutation-checked: dropping the lock check, the upgrade, the old key on resume, the old key in `migrateFile`, the close on failure, or the marker restore each fails a test
- [x] `make check` passes
- [x] README, DESIGN, GLOSSARY, CHANGELOG, [[Storage Format]], [[Security Model]], [[Unlock Flow]], [[Architecture Overview]]
- [ ] Independent verification
- [ ] Merged (held for the user's decision)

## Related
- [[ADR-003 Post-quantum vault key]]
- [[ADR-001 Scrypt-wrapped X25519 identity]]
- [[F01 Scrypt-wrapped identity]]
- [[F26 Vault lock file]]
- [[Roadmap]]
