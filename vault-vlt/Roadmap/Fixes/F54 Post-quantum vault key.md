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
  - internal/store/store.go
  - internal/store/layout.go
  - internal/crypto/identity_test.go
  - internal/crypto/vault_test.go
  - internal/store/pq_internal_test.go
  - internal/store/upgrade_internal_test.go
  - internal/store/retired_internal_test.go
  - internal/store/migrate_internal_test.go
  - internal/store/export_test.go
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
- **The upgrade (`Store.upgradeKey`, `migrate.go`).** `Open` calls it after taking the lock. For a vault opened with an X25519 key, `commitNewKey` commits the new key first:
  1. Claim: a new key, wrapped, is written exclusively to `vlt.migrating.age`. If another copy's claim is there, this Store stays on the old key.
  2. Check that `vlt.age` is still the file this Store was unlocked with (`wrappedKey`), so an upgrade another copy finished is never replaced.
  3. Keep the old key in `vlt.retired.age`, encrypted to the new key (`crypto.WrapIdentityToKey`).
  4. Check the claim, `vlt.age` and `vlt.retired.age` once more, then replace `vlt.age`. This is the commit: before it the vault is format 2, after it format 3.
  5. Write `vlt.json` (`{"format":3,"rewrite":true}`) and remove the claim.
  6. `rewriteRetired` re-encrypts each secret still on the old key, then clears `rewrite`.

  Nothing is encrypted to the new key before step 4, so an upgrade that stops or fails before it leaves a format-2 vault. An upgrade that can't claim, keep the old key or commit is logged and abandoned (removing its own claim). With the lock held, any leftover claim is stale, and `removeStaleClaim` deletes it before upgrading again.
- **The kept key.** The Store holds it as `retired`, and `decrypt` uses it for any file with an `X25519` stanza. A copy of vlt that had the vault open before the upgrade still saves with the old key: an older version, or one opened while another held the lock (it writes no lock of its own, so the upgrader can't see it). Those secrets stay readable, and move to the new key when saved again. `CopyTo` copies `vlt.retired.age`, and a passphrase change doesn't touch it. A file on the old key in a vault without `vlt.retired.age` (moved by an older vlt) fails with `errNoRetiredKey`, which says to copy the file over; a damaged `vlt.retired.age` is only logged. `Exists` and the nested-vault check (`hasVaultMarker`) know the file.
- **The upgrade waits while the vault is open elsewhere.** It, and the rewrite, run only if the Store holds the lock (`holdsLock`), so that a rewrite doesn't overwrite another copy's edit of the same file. A vault open elsewhere, or whose lock couldn't be written, opens as format 2 and is upgraded at a later unlock.
- **Never a lockout.** A rewrite that fails leaves `rewrite` set, and the next `Open` that holds the lock tries again; the file stays readable with the kept key. Only a cancelled context fails `Open`, which closes the Store (zeroing both keys and releasing the lock). `ChangePassphrase` and `CopyTo` work at every point; `ChangePassphrase` removes a leftover claim after replacing `vlt.age`, since the claim holds the key under the old passphrase.
- **No resume of an upgrade.** `Open` always reads the vault key from `vlt.age`. `vlt.migrating.age` is read only to resume a format-1 migration (`vlt.age` holding the legacy sentinel, or missing), which stays strict: one that fails fails `Open`. An X25519 key there is a format-1 migration an earlier vlt (0.1 to 0.3) began: it is finished as format 2, then upgraded. A `vlt.json` missing or stale after the commit is restored, with `rewrite` if the vault has a retired key.
- **Decision: upgrade on unlock, not on request.** The secrets that matter are in vaults that already exist. An upgrade the person must remember to ask for leaves them exposed.
- **Decision: keep the old key rather than fence out every old-key writer.** No check can see every copy that holds the old key (an older vlt can't be changed), and age can't encrypt one file to both kinds of key. Keeping the old key, protected by the new one, makes every such file readable whatever happens.
- **Decision: commit first, then rewrite.** With one commit point, there is never a vault whose secrets need a key that isn't in `vlt.age` or `vlt.retired.age`, and nothing to resume: an upgrade that stops is made again from the start.

## Outcome
Three independent verifications of the first version:
- **Code.** The first version threw the old key away and failed the unlock on any error. Reproduced with tests: a copy opened "elsewhere" that saved after another copy upgraded the vault wrote secrets nothing could read; one group folder the upgrade couldn't write locked the vault for every version of vlt; and an older copy changing the passphrase mid-upgrade, followed by a crash, made neither passphrase work (reported as a wrong passphrase). The second version fixed all three by keeping the old key, still rewriting secrets before replacing `vlt.age` and resuming from `vlt.migrating.age`. The review also found that a slow resume could undo a later passphrase change, and that a move retried after an upgrade was reported as "vault exists" (it is now a stale copy, since the kept key reads the old files).
- **Tests and tooling.** `make check`, `-race -count=5` clean. Ten mutations survived the branch's tests (the exclusive write of the staged key, `holdsLock` ignoring the token, the order of the last steps, the marker written for a key still X25519, `openWithoutKeyFile`'s format test, a missing `vlt.age` on resume, and others); its scratch tests killed them and are in `upgrade_internal_test.go`, adapted to each design since, with an upgrade over SFTP, nested vaults and junk files, cancel, and `ChangePassphrase` and `CopyTo` after an upgrade. `hasFormatMarker`, used only by tests, moved to `export_test.go`. Mutations that only drop a `Zero` call are not visible through the API and were left.
- **Documentation.** The lock-file history (every release has it), the size cost (about 1.5 KB per secret, the ML-KEM-768 encapsulation), format 3 in [[Scrypt Cost Model]], the upgrade in the state diagram, and failure wording.

A second round of code, tests and documentation reviews, of the second version, found that keeping the old key wasn't enough while the upgrade resumed from `vlt.migrating.age`:
- a second upgrade could replace a finished one and lose its key;
- an older copy's passphrase change, or a damaged `vlt.retired.age`, could keep the vault from opening;
- a resume rewrote secrets without the lock;
- a key not yet kept could be written to.

The third version (commit 96e4ca7) commits the new key first, as described above, and drops the resume, the fallback to `vlt.age`, and the refusals of `ChangePassphrase` and `CopyTo` (`errMigrationUnfinished`, `replacedKey`, `finishUpgrade`, `completeMigration`). The reviews' tests, adapted, are in `retired_internal_test.go`; new ones cover a commit raced by another copy and an upgrade another copy finished first.

## Acceptance criteria
- [x] New vaults: hybrid key, format 3, secrets with a single `mlkem768x25519` stanza (`TestCreate_MakesAPostQuantumFormat3Vault`, `TestEncrypt_UsesTheHybridPostQuantumRecipientOnly`)
- [x] A format-2 vault is upgraded on unlock: every secret readable and re-encrypted, `vlt.age` post-quantum, format 3, no leftover claim; two scrypts once, then one per unlock (`TestOpen_UpgradesAFormat2VaultToAPostQuantumKey`, `TestUpgrade_UpgradesARemoteFormat2Vault`)
- [x] Not upgraded while open elsewhere or without the lock, nor when another copy has claimed it; an upgrade another copy finished is never replaced, and a commit is abandoned if `vlt.age` changes just before (`TestOpen_LeavesAFormat2VaultOpenElsewhereForLater`, `TestUpgrade_NoUpgradeWithoutTheLock`, `TestUpgrade_UpgradeNeverOverwritesAnotherCopysNewKey`, `TestUpgrade_NeverReplacesAnUpgradeAnotherCopyFinished`, `TestUpgrade_AbandonsItsCommitIfVltAgeChangesJustBefore`)
- [x] Secrets saved with the old key after the upgrade stay readable, across a passphrase change and a move, and move to the new key when saved (`TestOpen_SavesByACopyStillHoldingTheOldKeyStayReadable`, `TestUpgrade_StaleLegacyStoreWritesAfterUpgradeElsewhere`, `TestUpgrade_KeepsTheOldKeyEncryptedToTheNewOneAcrossAPassphraseChange`, `TestCopyTo_CarriesTheOldKeyWithAnUpgradedVault`)
- [x] An upgrade stopped before its commit is made again, with its stale claim removed; one stopped just after it is finished; a leftover claim never overrides `vlt.age` (`TestOpen_AnUpgradeStoppedBeforeItsCommitIsMadeAgain`, `TestOpen_AnUpgradeStoppedJustAfterItsCommitIsFinished`, `TestUpgrade_ALeftoverStagedKeyNeverOverridesVltAge`)
- [x] An older copy's passphrase change before the commit is kept; a passphrase change removes a leftover claim (`TestOpen_AnOlderCopysPassphraseChangeBeforeTheCommitIsKept`, `TestChangePassphrase_RemovesAClaimHoldingTheKeyUnderTheOldPassphrase`)
- [x] A key that can't be kept, or a failed swap of `vlt.age`, leaves `vlt.age` alone; a secret that can't be rewritten, or a listing that fails, still unlocks, and the next unlock rewrites it (`TestUpgrade_AnUpgradeThatCantKeepTheOldKeyLeavesVltAgeAlone`, `TestUpgrade_AFailedKeySwapLeavesTheOldKeyAndUpgradesNextTime`, `TestOpen_AnUpgradeThatCantRewriteASecretStillUnlocksAndFinishesLater`, `TestUpgrade_ARemoteUpgradeThatCantRewriteAFileFinishesLater`, `TestUpgrade_AnUpgradeThatCantListTheSecretsStillUnlocks`)
- [x] `ChangePassphrase` and `CopyTo` work after an upgrade and with secrets left to rewrite (`TestUpgrade_ChangePassphraseAndCopyToAfterUpgrade`, `TestCopyTo_MovesAVaultWithSecretsLeftToRewrite`)
- [x] A damaged `vlt.retired.age` doesn't stop the unlock and loses only files still on the old key; without it, such a file says why (`TestOpen_ADamagedRetiredKeyDoesntStopTheUnlock`, `TestOpen_ADamagedRetiredKeyLosesOnlyFilesStillOnTheOldKey`, `TestGet_SaysWhyAFileOnThePreviousKeyCantBeRead`)
- [x] A format-1 migration that an earlier vlt began is finished and upgraded; a format-1 vault migrates straight to format 3 (`TestOpen_FinishesAFormat1MigrationAnEarlierVltBeganAndUpgradesIt`, `TestOpen_MigratesAFormat1VaultStraightToAPostQuantumKey`, `TestUpgrade_ResumeWithVltAgeMissing`)
- [x] A cancelled upgrade fails the unlock, leaves no lock, and the next unlock upgrades (`TestUpgrade_CancelledUpgradeFailsOpenAndResumes`)
- [x] A format-2 vault without `vlt.age` is still `ErrKeyMissing`; format 4 is refused (`TestOpen_AFormat2VaultWithoutItsKeyIsStillKeyMissing`, `TestStore_Open_RejectsNewerFormat`)
- [x] The retired key is zeroed with the vault key; another vault's files and nested vaults are left alone (`TestZeroKey_AlsoZeroesTheRetiredKey`, `TestUpgrade_AnotherVaultsX25519FileIsLeftAloneAndListedUnreadable`, `TestUpgrade_UpgradeLeavesNestedVaultAndUnreadableFilesAlone`, `TestCopyTo_RefusesToResumeOverAnotherVaultsRetiredKey`)
- [x] `make check` passes
- [x] README, DESIGN, GLOSSARY, CHANGELOG, [[Storage Format]], [[Security Model]], [[Unlock Flow]], [[Architecture Overview]], [[ADR-003 Post-quantum vault key]]
- [x] Independent verification of the first version (code, tests and tooling, documentation) and of the second (code, tests)
- [ ] Independent verification of the third version (commit first, then rewrite): not yet done
- [ ] Merged (held for the user's decision)

## Related
- [[ADR-003 Post-quantum vault key]]
- [[ADR-001 Scrypt-wrapped X25519 identity]]
- [[F01 Scrypt-wrapped identity]]
- [[F26 Vault lock file]]
- [[Roadmap]]
