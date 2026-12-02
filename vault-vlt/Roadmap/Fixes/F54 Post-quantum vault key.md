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
  - internal/store/races_internal_test.go
  - internal/store/oldcopy_internal_test.go
  - internal/store/unconfirmed_internal_test.go
  - internal/store/unconfirmed_passphrase_internal_test.go
  - internal/store/unconfirmed_races_internal_test.go
  - internal/store/export_test.go
  - internal/store/vault_test.go
  - internal/ui/app.go
  - internal/ui/undone_internal_test.go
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
  3. Keep the old key in `vlt.retired.age`, encrypted to the new key (`crypto.WrapIdentityToKey`), and the new key, wrapped as in the claim, in `vlt.unconfirmed.age` (exclusively).
  4. Check the claim, `vlt.age`, `vlt.retired.age` and `vlt.unconfirmed.age` once more, then replace `vlt.age`. This is the commit: before it the vault is format 2, after it format 3.
  5. Write `vlt.json` (`{"format":3,"rewrite":true,"upgraded":…}`, with the time of the commit) and remove the claim.
  6. `rewriteRetired` re-encrypts each secret still on the old key, then clears `rewrite`.

  No secret is encrypted to the new key before step 4, so an upgrade that stops or fails before it leaves a format-2 vault. An upgrade that can't claim, keep its keys or commit is logged and abandoned (removing its own claim, and its `vlt.unconfirmed.age` if unchanged). A failed swap of `vlt.age` at the commit keeps `vlt.unconfirmed.age`, in case the write landed after all: the next unlock finds the new key in one file or the other and finishes the upgrade with it. With a key in `vlt.age`, any leftover claim is stale, and `removeStaleClaim` deletes it on every `Open`, with or without the lock: older vlt can't open a vault that has one, and a copy upgrading meanwhile abandons at its own check.
- **The retired key.** The Store holds it as `retired`, and `decrypt` uses it for any file with an `X25519` stanza. A copy of vlt that had the vault open before the upgrade still saves with the old key: an older version, or one opened while another held the lock (it writes no lock of its own, so the upgrader can't see it). Those secrets stay readable, and move to the new key when saved again. `CopyTo` copies `vlt.retired.age`, and a passphrase change doesn't touch it. A file on the old key in a vault without `vlt.retired.age` (moved by an older vlt) fails with `errNoRetiredKey`, which says to copy the file over; a damaged `vlt.retired.age` is only logged. `Exists` and the nested-vault check (`hasVaultMarker`) know the file.
- **The upgrade waits while the vault is open elsewhere.** It, and the rewrite, run only if the Store holds the lock (`holdsLock`), so that a rewrite doesn't overwrite another copy's edit of the same file. A vault open elsewhere, or whose lock couldn't be written, opens as format 2 and is upgraded at a later unlock.
- **Never a lockout.** A rewrite that fails leaves `rewrite` set, and the next `Open` that holds the lock tries again; the file stays readable with the retired key. Only a cancelled context fails `Open`, which closes the Store (zeroing both keys and releasing the lock). In the copy that upgrades, `ChangePassphrase` and `CopyTo` work at every point; `ChangePassphrase` removes a leftover claim after replacing `vlt.age`, since the claim holds the key under the old passphrase. A copy that already had the vault open when another upgraded it (an older version, or one opened with *Open Anyway*) can't change the passphrase until it unlocks again.
- **Guards against older copies writing `vlt.age`** (commit cd9f52d). vlt 0.1 to 0.3 know nothing of upgrades, so:
  - no upgrade runs in the `Open` that resumed or finished a format-1 migration (`Store.migrated`): an older copy may be finishing the same migration, unlocked, and would write its X25519 key into `vlt.age` after the commit. It waits for the next unlock;
  - `ChangePassphrase` re-reads `vlt.age` just before replacing it and refuses, unchanged, if another copy changed it meanwhile (`errKeyFileChanged`), so it never brings back a key the vault no longer uses or undoes another copy's change;
  - a stale claim is removed on every `Open` that reads a key from `vlt.age` (above).
- **The unconfirmed key** (commits 4e12aef and f545684). An older copy already in the middle of writing `vlt.age` during the commit (finishing a format-1 migration that spans two of this version's unlocks, or changing the passphrase without holding the lock) can still put its X25519 key back after it. So the new key stays in `vlt.unconfirmed.age` until `confirmUpgrade`, in a later `Open` that holds the lock at least `confirmAfter` (an hour) after the commit by that computer's clock, finds the post-quantum key still in `vlt.age` and removes the file and `upgraded`. A time not recorded (`vlt.json` couldn't be written at the commit, or was lost) is recorded by the first such unlock, and the hour starts from it. `confirmAfter` is a heuristic: it compares the time the upgrading computer recorded with the unlocking computer's clock, so clocks set far apart shorten or lengthen it. An unreadable `vlt.unconfirmed.age` is logged and doesn't fail `Open`. Until then, an `Open` that finds an X25519 key in `vlt.age` and `vlt.unconfirmed.age` beside it:
  - with the same passphrase, and the retired key the upgrade kept being the one in `vlt.age` (`holdUnconfirmed`), reads with both keys (`Store.unconfirmed`) and, holding the lock, writes the new key back to `vlt.age` (`restoreUpgrade`, unless `vlt.age` changed since the unlock). A missing `vlt.retired.age` (lost, or not copied) is written again from the key in `vlt.age` first (`rekeepRetired`). An older copy's write landing between `restoreUpgrade`'s check and its write is overwritten: nothing is lost, since that copy's saves are read with the retired key, but a passphrase it set there is replaced by the one the restore writes. Without the lock it saves with the key in `vlt.age`, and `ChangePassphrase` refuses, unchanged (`errRestorePending`). This also finishes an upgrade stopped between step 3 and its commit;
  - otherwise (the older copy also changed the passphrase, or the X25519 key isn't the one the upgrade retired) the upgrade is undone for this Store (`Store.UpgradeUndone`): secrets on the new key fail with `ErrUpgradeUndone` (unless the same passphrase opened `vlt.unconfirmed.age`, which then reads them), `ChangePassphrase` refuses with it, unchanged, no upgrade runs, and `vlt.unconfirmed.age` is left alone. The UI says so after unlocking ("Some secrets can't be read"), and that the passphrase from before helps if an older copy changed it;
  - a passphrase that `vlt.age` refuses is tried on `vlt.unconfirmed.age` (`openUnconfirmed`): the passphrase from before the older copy's change opens it, the Store reads with both keys, and, holding the lock, writes the new key back, under that passphrase. Without `vlt.retired.age` it can't hold the key in `vlt.age`, so it refuses saves (`errRestorePending`) until the new key is back in `vlt.age`, since copies holding that key couldn't read them.

  `ChangePassphrase`, in a Store holding the post-quantum key, moves `vlt.unconfirmed.age` to the new passphrase before replacing `vlt.age` (`moveUnconfirmed`), and puts it back if `vlt.age` can't be replaced (`unmoveUnconfirmed`; if that fails too, the change is reported as maybe changed). One that can't be moved is removed; one that can be neither moved nor removed refuses the change, unchanged. A change cut short between the two files leaves the new passphrase opening `vlt.unconfirmed.age`, so the next unlock with it finishes the change, and the old passphrase can't open that file to undo it. A Store still on the X25519 key leaves the file alone: it is another copy's upgrade. `CopyTo` copies the file, `Exists` and `hasVaultMarker` know it, and `ZeroKey` zeroes the unconfirmed key. A normal unlock still costs one scrypt; a wrong passphrase costs two while the file exists, and so do an unlock that finds the old key put back and a recovery.
- **No resume of an upgrade.** `Open` always reads the vault key from `vlt.age`. `vlt.migrating.age` is read only to resume a format-1 migration (`vlt.age` holding the legacy sentinel, or missing), which stays strict: one that fails fails `Open`. An X25519 key there is a format-1 migration an earlier vlt (0.1 to 0.3) began: it is finished as format 2, then upgraded. A `vlt.json` missing or stale after the commit is restored, with `rewrite` if the vault has a retired key.
- **Decision: upgrade on unlock, not on request.** The secrets that matter are in vaults that already exist. An upgrade the person must remember to ask for leaves them exposed.
- **Decision: keep the old key rather than fence out every old-key writer.** No check can see every copy that holds the old key (an older vlt can't be changed), and age can't encrypt one file to both kinds of key. Keeping the old key, protected by the new one, makes every such file readable whatever happens.
- **Decision: commit first, then rewrite.** With one commit point, there is never a vault whose secrets need a key that isn't in `vlt.age` or `vlt.retired.age`, and nothing to resume: an upgrade that stops is made again from the start.

## Outcome
Three independent verifications of the first version:
- **Code.** The first version threw the old key away and failed the unlock on any error. Reproduced with tests: a copy opened "elsewhere" that saved after another copy upgraded the vault wrote secrets nothing could read; one group folder the upgrade couldn't write locked the vault for every version of vlt; and an older copy changing the passphrase mid-upgrade, followed by a crash, made neither passphrase work (reported as a wrong passphrase). The second version fixed all three by keeping the old key, still rewriting secrets before replacing `vlt.age` and resuming from `vlt.migrating.age`. The review also found that a slow resume could undo a later passphrase change, and that a move retried after an upgrade was reported as "vault exists" (it is now a stale copy, since the retired key reads the old files).
- **Tests and tooling.** `make check`, `-race -count=5` clean. Ten mutations survived the branch's tests (the exclusive write of the staged key, `holdsLock` ignoring the token, the order of the last steps, the marker written for a key still X25519, `openWithoutKeyFile`'s format test, a missing `vlt.age` on resume, and others); its scratch tests killed them and are in `upgrade_internal_test.go`, adapted to each design since, with an upgrade over SFTP, nested vaults and junk files, cancel, and `ChangePassphrase` and `CopyTo` after an upgrade. `hasFormatMarker`, used only by tests, moved to `export_test.go`. Mutations that only drop a `Zero` call are not visible through the API and were left.
- **Documentation.** The lock-file history (every release has it), the size cost (about 1.5 KB per secret, the ML-KEM-768 encapsulation), format 3 in [[Scrypt Cost Model]], the upgrade in the state diagram, and failure wording.

A second round of code, tests and documentation reviews, of the second version, found that keeping the old key wasn't enough while the upgrade resumed from `vlt.migrating.age`:
- a second upgrade could replace a finished one and lose its key;
- an older copy's passphrase change, or a damaged `vlt.retired.age`, could keep the vault from opening;
- a resume rewrote secrets without the lock;
- a key not yet kept could be written to.

The third version (commit 96e4ca7) commits the new key first, as described above, and drops the resume, the fallback to `vlt.age`, and the refusals of `ChangePassphrase` and `CopyTo` (`errMigrationUnfinished`, `replacedKey`, `finishUpgrade`, `completeMigration`). The reviews' tests, adapted, are in `retired_internal_test.go`; new ones cover a commit raced by another copy and an upgrade another copy finished first.

A third round of code, tests and documentation reviews, of the third version, found:
- **Older-copy races**, reproduced with v0.3.0's own code: an older copy finishing a format-1 migration wrote its X25519 key back into `vlt.age` after this version had resumed the same migration, upgraded and rewritten every secret, so no secret could be read. Related: a passphrase change by this version, made while another copy replaced `vlt.age`, could bring back a key the vault no longer uses or undo the other copy's change; and a stale claim, removed only by an `Open` holding the lock, kept older vlt out of the vault meanwhile.
- **Eight surviving mutations**, now killed by `races_internal_test.go`.
- **Documentation wording**: what is encrypted to the new key before the commit, when older vlt can't open the vault, which copy can still change the passphrase, and others, fixed in the docs.

Commit cd9f52d adds the three guards above (no upgrade in the `Open` that finished a format-1 migration, the re-read of `vlt.age` in `ChangePassphrase`, a stale claim removed on every `Open`), with `races_internal_test.go` and `oldcopy_internal_test.go`. That left one risk, an older copy already in the middle of writing `vlt.age` during the commit, which the docs met only with advice to quit older copies first.

The fourth version (commit 4e12aef), which the user chose over that advice alone, keeps the new key in `vlt.unconfirmed.age` until a later unlock confirms it, as described above. `unconfirmed_internal_test.go` covers: the key kept until an unlock an hour later; an upgrade an older copy undid, put back with the same passphrase, and read but left for later while open elsewhere; one undone by an older copy's passphrase change, reported and recovered with the passphrase from before; a wrong passphrase still wrong; an upgrade stopped after keeping its keys, finished with that key; an X25519 key the upgrade didn't retire, left alone; a passphrase change, a move and `Exists` with the file; no write-back over a `vlt.age` changed since unlock; and a commit abandoned if the file is replaced just before. Quitting older copies before upgrading stays good practice, no longer the only safeguard.

A fourth round of code and tests reviews, of 4e12aef, confirmed four bugs, fixed in f545684:
- `ChangePassphrase` in a Store still on the X25519 key overwrote another copy's `vlt.unconfirmed.age`, the only file holding a key that copy had just committed;
- the old passphrase could still open `vlt.unconfirmed.age` after a passphrase change (when the file couldn't be moved or removed, or after a crash between the two writes), and unlocking with it undid the change;
- a Store unlocked with the passphrase from before an older copy's change, without `vlt.retired.age`, saved with the post-quantum key while `vlt.age` held the X25519 key, so copies holding that key couldn't read those saves;
- an upgrade whose time wasn't recorded in `vlt.json` (its marker write failed) was confirmed at the very next unlock.

f545684 also keeps `vlt.unconfirmed.age` after a failed swap of `vlt.age` at the commit, in case the write landed (a plausible concern the review raised), writes a lost `vlt.retired.age` again when an undone upgrade is put back, logs an unreadable `vlt.unconfirmed.age` instead of failing `Open`, and no longer assumes a passphrase change in the undone-upgrade message (`ErrUpgradeUndone` and the dialog). The reviews' tests, adapted, are in `unconfirmed_passphrase_internal_test.go`, `unconfirmed_races_internal_test.go`, `unconfirmed_internal_test.go` and, for the dialog, `internal/ui/undone_internal_test.go`. Known limits the review raised: `confirmAfter` is a heuristic between two computers' clocks, and an older copy's write landing inside `restoreUpgrade` is overwritten, as above.

## Acceptance criteria
- [x] New vaults: hybrid key, format 3, secrets with a single `mlkem768x25519` stanza (`TestCreate_MakesAPostQuantumFormat3Vault`, `TestEncrypt_UsesTheHybridPostQuantumRecipientOnly`)
- [x] A format-2 vault is upgraded on unlock: every secret readable and re-encrypted, `vlt.age` post-quantum, format 3, no leftover claim; two scrypts once, then one per unlock (`TestOpen_UpgradesAFormat2VaultToAPostQuantumKey`, `TestUpgrade_UpgradesARemoteFormat2Vault`)
- [x] Not upgraded while open elsewhere or without the lock, nor when another copy has claimed it; an upgrade another copy finished is never replaced, and a commit is abandoned if `vlt.age` changes just before (`TestOpen_LeavesAFormat2VaultOpenElsewhereForLater`, `TestOpen_AVaultWithSecretsLeftToRewriteOpenElsewhereIsReadAndLeftForLater`, `TestUpgrade_NoUpgradeWithoutTheLock`, `TestUpgrade_UpgradeNeverOverwritesAnotherCopysNewKey`, `TestUpgrade_NeverReplacesAnUpgradeAnotherCopyFinished`, `TestUpgrade_AbandonsItsCommitIfVltAgeChangesJustBefore`, `TestUpgrade_AbandonsItsCommitIfTheKeptOldKeyIsReplacedJustBefore`, `TestUpgrade_AbandonsItsCommitIfItsClaimIsReplacedAndLeavesTheOtherClaim`, `TestUpgrade_LeavesTheOldKeyAnotherCopysUpgradeKeptAlone`)
- [x] Secrets saved with the old key after the upgrade stay readable, across a passphrase change and a move, and move to the new key when saved (`TestOpen_SavesByACopyStillHoldingTheOldKeyStayReadable`, `TestUpgrade_StaleLegacyStoreWritesAfterUpgradeElsewhere`, `TestUpgrade_KeepsTheOldKeyEncryptedToTheNewOneAcrossAPassphraseChange`, `TestCopyTo_CarriesTheOldKeyWithAnUpgradedVault`)
- [x] An upgrade stopped before its commit is made again, with its stale claim removed; one stopped just after it is finished; a leftover claim never overrides `vlt.age` (`TestOpen_AnUpgradeStoppedBeforeItsCommitIsMadeAgain`, `TestOpen_AnUpgradeStoppedJustAfterItsCommitIsFinished`, `TestUpgrade_ALeftoverStagedKeyNeverOverridesVltAge`)
- [x] An older copy's passphrase change before the commit is kept; a passphrase change removes a leftover claim, and is refused, unchanged, if `vlt.age` changed meanwhile; a stale claim is removed even while the vault is open elsewhere (`TestOpen_AnOlderCopysPassphraseChangeBeforeTheCommitIsKept`, `TestChangePassphrase_RemovesAClaimHoldingTheKeyUnderTheOldPassphrase`, `TestChangePassphrase_RefusesWhenVltAgeChangedMeanwhile`, `TestOpen_RemovesAStaleClaimEvenWhileTheVaultIsOpenElsewhere`)
- [x] A key that can't be kept, or a failed swap of `vlt.age`, leaves `vlt.age` alone; a secret that can't be rewritten, or a listing that fails, still unlocks, and the next unlock rewrites it (`TestUpgrade_AnUpgradeThatCantKeepTheOldKeyLeavesVltAgeAlone`, `TestUpgrade_AFailedKeySwapLeavesTheOldKeyAndUpgradesNextTime`, `TestOpen_AnUpgradeThatCantRewriteASecretStillUnlocksAndFinishesLater`, `TestUpgrade_ARemoteUpgradeThatCantRewriteAFileFinishesLater`, `TestUpgrade_AnUpgradeThatCantListTheSecretsStillUnlocks`)
- [x] `ChangePassphrase` and `CopyTo` work after an upgrade and with secrets left to rewrite (`TestUpgrade_ChangePassphraseAndCopyToAfterUpgrade`, `TestCopyTo_MovesAVaultWithSecretsLeftToRewrite`)
- [x] A damaged `vlt.retired.age` doesn't stop the unlock and loses only files still on the old key; without it, such a file says why (`TestOpen_ADamagedRetiredKeyDoesntStopTheUnlock`, `TestOpen_ADamagedRetiredKeyLosesOnlyFilesStillOnTheOldKey`, `TestGet_SaysWhyAFileOnThePreviousKeyCantBeRead`, `TestOpen_ARewriteFlagWithoutTheOldKeyStillUnlocks`)
- [x] A format-1 migration that an earlier vlt began is finished and upgraded; a format-1 vault migrates straight to format 3 (`TestOpen_FinishesAFormat1MigrationAnEarlierVltBeganAndUpgradesItAtTheNextUnlock`, `TestOpen_AnOlderCopyFinishingAFormat1MigrationAfterTheUpgradeLosesNothing`, `TestOpen_MigratesAFormat1VaultStraightToAPostQuantumKey`, `TestUpgrade_ResumeWithVltAgeMissing`)
- [x] A cancelled upgrade fails the unlock, leaves no lock, and the next unlock upgrades (`TestUpgrade_CancelledUpgradeFailsOpenAndUpgradesNextTime`, `TestUpgrade_ACancelledUnlockDoesNotUpgrade`)
- [x] A format-2 vault without `vlt.age` is still `ErrKeyMissing`; format 4 is refused (`TestOpen_AFormat2VaultWithoutItsKeyIsStillKeyMissing`, `TestStore_Open_RejectsNewerFormat`)
- [x] The retired key is zeroed with the vault key; another vault's files and nested vaults are left alone (`TestZeroKey_AlsoZeroesTheRetiredKey`, `TestUpgrade_AnotherVaultsX25519FileIsLeftAloneAndListedUnreadable`, `TestUpgrade_UpgradeLeavesNestedVaultAndUnreadableFilesAlone`, `TestCopyTo_RefusesToResumeOverAnotherVaultsRetiredKey`, `TestExists_AFolderHoldingOnlyARetiredKeyIsAVault`)
- [x] `make check` passes
- [x] README, DESIGN, GLOSSARY, CHANGELOG, [[Storage Format]], [[Security Model]], [[Unlock Flow]], [[Architecture Overview]], [[ADR-003 Post-quantum vault key]]
- [x] Independent verification of the first version (code, tests and tooling, documentation) and of the second (code, tests and documentation)
- [x] Independent verification of the third version (commit first, then rewrite): code, tests and documentation. The guards in cd9f52d that followed were checked by their own tests and mutations, not by a fresh review
- [x] An upgrade's key stays in `vlt.unconfirmed.age` until a later unlock, holding the lock an hour after the commit, confirms it; an older copy putting the old key back is undone with the same passphrase, and, after an older copy's passphrase change, reported and recovered with the passphrase from before (`TestUpgrade_KeepsTheNewKeyUnconfirmedUntilALaterUnlock`, `TestOpen_RecoversAnUpgradeAnOlderCopyUndidWithTheSamePassphrase`, `TestOpen_ReadsAnUndoneUpgradeWhileOpenElsewhereAndWritesWithTheKeyInVltAge`, `TestOpen_AnUpgradeUndoneByAnOlderCopysPassphraseChangeIsReportedAndKept`, `TestOpen_WrongPassphraseIsStillWrongWithAnUnconfirmedKey`, `TestOpen_AnUpgradeStoppedAfterKeepingItsKeysIsFinishedWithThatKey`, `TestOpen_AnUndoneUpgradeWithAnotherOldKeyIsLeftAlone`, `TestChangePassphrase_MovesTheUnconfirmedKeyToTheNewPassphrase`, `TestCopyTo_CarriesTheUnconfirmedKey`, `TestExists_AFolderHoldingOnlyAnUnconfirmedKeyIsAVault`, `TestOpen_DoesntPutAnUpgradeBackOverAVltAgeThatChangedSinceUnlock`, `TestUpgrade_AbandonsItsCommitIfTheUnconfirmedKeyIsReplacedJustBefore`)
- [x] A passphrase change moves the unconfirmed key first, only in a Store on the post-quantum key, puts it back or is refused when it must, and a change cut short is finished by the new passphrase; recovery without the retired key refuses saves; a missing upgrade time waits an hour; a lost retired key is kept again; a failed key swap keeps the unconfirmed key; the dialog explains the recovery (`TestChangePassphrase_TheOldPassphraseNoLongerOpensAnUnconfirmedUpgrade`, `TestChangePassphrase_RemovesAnUnconfirmedKeyItCannotRewrap`, `TestChangePassphrase_ThatCantReplaceVltAgeLeavesNeitherFileOnTheNewPassphrase`, `TestChangePassphrase_IsRefusedWhenTheUnconfirmedKeyCantBeMovedOrRemoved`, `TestChangePassphrase_OnTheOldKeyLeavesAnotherCopysUnconfirmedKeyAlone`, `TestOpen_FinishesAPassphraseChangeCutShortBetweenItsTwoFiles`, `TestOpen_RefusesSavesItCouldntMakeReadableToTheKeyInVltAge`, `TestOpen_RecordsAMissingUpgradeTimeAndConfirmsAnHourLater`, `TestOpen_AnUpgradeWhoseTimeWasntRecordedStillWaitsBeforeConfirming`, `TestOpen_RecoversAnUndoneUpgradeWhoseRetiredKeyWasLost`, `TestUpgrade_AFailedKeySwapKeepsTheNewKeyForTheNextUnlock`, `TestUpgrade_AnAbandonedCommitLeavesNoUnconfirmedKey`, `TestApp_UnlockingAVaultWhoseUpgradeWasUndoneExplainsHowToRecover`, `TestApp_UnlockingAnOrdinaryVaultShowsNoUndoneUpgradeDialog`)
- [x] Independent verification of the fourth version (the unconfirmed key), first part: code and tests reviews of 4e12aef; their four confirmed bugs fixed in f545684
- [ ] Independent verification of the fourth version, second part: a re-review of f545684 (running)
- [ ] Merged (held for the user's decision)

## Related
- [[ADR-003 Post-quantum vault key]]
- [[ADR-001 Scrypt-wrapped X25519 identity]]
- [[F01 Scrypt-wrapped identity]]
- [[F26 Vault lock file]]
- [[F49 Store owns its lock file]]
- [[Roadmap]]
