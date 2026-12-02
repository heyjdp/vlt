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
  - internal/store/keycopy_internal_test.go
  - internal/store/keycopy_passphrase_internal_test.go
  - internal/store/keycopy_races_internal_test.go
  - internal/store/keycopy_commit_internal_test.go
  - internal/store/keycopy_faults_internal_test.go
  - internal/store/keycopy_copies_internal_test.go
  - internal/store/keycopy_layout_internal_test.go
  - internal/store/keycopy_restore_internal_test.go
  - internal/store/keycopy_guards_internal_test.go
  - internal/store/export_test.go
  - internal/store/vault_test.go
  - internal/ui/app.go
  - internal/ui/undone_internal_test.go
  - internal/ui/settings.go
  - internal/ui/settings_test.go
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
  3. Keep a copy of the new key, wrapped as in the claim, in `vlt.keycopy.age` (exclusively), then the old key in `vlt.retired.age`, encrypted to the new key (`crypto.WrapIdentityToKey`).
  4. Check the claim, `vlt.age`, `vlt.keycopy.age` and `vlt.retired.age` once more, then replace `vlt.age`. This is the commit: before it the vault is format 2, after it format 3.
  5. Write `vlt.json` (`{"format":3,"rewrite":true}`) and remove the claim.
  6. `rewriteRetired` re-encrypts each secret still on the old key, then clears `rewrite`.

  No secret is encrypted to the new key before step 4, so an upgrade that stops or fails before it leaves a format-2 vault. An upgrade that can't claim, keep its keys or commit is logged and abandoned (removing its own claim, and its `vlt.keycopy.age` if unchanged, unless `vlt.age` now holds that key: another copy put it there, taking this key copy for an undone upgrade's; and if `vlt.age` holds it just after the removal, the key copy is written back). A swap of `vlt.age` at the commit that surely failed removes the key copy too; one that may have landed (`writeUncertain`, a lost reply) keeps it: the next unlock finds the new key in one file or the other and finishes the upgrade with it. Since the key copy is written exclusively before the retired key, and nothing removes it as stale, a second upgrade a misleading lock let start stops there and never overwrites another upgrade's retired key. With a key in `vlt.age`, any leftover claim is stale, and `removeStaleClaim` deletes it on every `Open`, with or without the lock: older vlt can't open a vault that has one, and a copy upgrading meanwhile abandons at its own check.
- **The retired key.** The Store holds it as `retired`, and `decrypt` uses it for any file with an `X25519` stanza. A copy of vlt that had the vault open before the upgrade still saves with the old key: an older version, or one opened while another held the lock (it writes no lock of its own, so the upgrader can't see it). Those secrets stay readable, and move to the new key when saved again. `CopyTo` copies `vlt.retired.age`, and a passphrase change doesn't touch it. A file on the old key in a vault without `vlt.retired.age` (moved by an older vlt) fails with `errNoRetiredKey`, which says to copy the file over; a damaged `vlt.retired.age` is only logged. `Exists` and the nested-vault check (`hasVaultMarker`) know the file.
- **The upgrade waits while the vault is open elsewhere.** It, and the rewrite, run only if the Store holds the lock (`holdsLock`), so that a rewrite doesn't overwrite another copy's edit of the same file. A vault open elsewhere, or whose lock couldn't be written, opens as format 2 and is upgraded at a later unlock.
- **Never a lockout.** A rewrite that fails leaves `rewrite` set, and the next `Open` that holds the lock tries again; the file stays readable with the retired key. Only a cancelled context fails `Open`, which closes the Store (zeroing both keys and releasing the lock). In the copy that upgrades, `ChangePassphrase` and `CopyTo` work at every point; `ChangePassphrase` removes a leftover claim after replacing `vlt.age`, since the claim holds the key under the old passphrase. A copy that already had the vault open when another upgraded it (an older version, or one opened with *Open Anyway*) can't change the passphrase until it unlocks again.
- **Guards against older copies writing `vlt.age`** (commit cd9f52d). vlt 0.1 to 0.3 know nothing of upgrades, so:
  - no upgrade runs in the `Open` that resumed or finished a format-1 migration (`Store.migrated`): an older copy may be finishing the same migration, unlocked, and would write its X25519 key into `vlt.age` after the commit. It waits for the next unlock;
  - `ChangePassphrase` re-reads `vlt.age` just before replacing it and refuses, unchanged, if another copy changed it meanwhile (`errKeyFileChanged`), so it never brings back a key the vault no longer uses or undoes another copy's change;
  - a stale claim is removed on every `Open` that reads a key from `vlt.age` (above).
- **The key copy** (commits 4e12aef, f545684, 0303efc, ac48ac5, e6dd2c3 and 70d0466). An older copy already in the middle of writing `vlt.age` during the commit (finishing a format-1 migration that spans two of this version's unlocks, or changing the passphrase without holding the lock; or later, if it was paused mid-write) can still put its X25519 key back after it. So a copy of the new key is kept for good in `vlt.keycopy.age`: older vlt never writes it, and nothing removes it as stale. An unreadable `vlt.keycopy.age` is logged and doesn't fail `Open`. An `Open` that finds an X25519 key in `vlt.age` and `vlt.keycopy.age` beside it:
  - with the same passphrase, and the retired key the upgrade kept being the one in `vlt.age` (`holdKeyCopy`), reads with both keys (`Store.pqKey`) and, holding the lock, writes the new key back to `vlt.age` (`restoreUpgrade`, unless `vlt.age` changed since the unlock), and writes the key copy again if an upgrade abandoned meanwhile removed it. A missing `vlt.retired.age` (lost, or not copied) is written again from the key in `vlt.age` first (`rekeepRetired`), and if it can't be, the upgrade isn't put back. An older copy's write landing between `restoreUpgrade`'s check and its write is overwritten: nothing is lost, since that copy's saves are read with the retired key, but a passphrase it set there is replaced by the one the restore writes. Without the lock it saves with the key in `vlt.age`, and `ChangePassphrase` refuses, unchanged (`errRestorePending`). This also finishes an upgrade stopped between step 3 and its commit, or whose key swap may have failed;
  - otherwise (the older copy also changed the passphrase, or the X25519 key isn't the one the upgrade retired) the upgrade is undone for this Store (`Store.UpgradeUndone`): secrets on the new key fail with `ErrUpgradeUndone` (unless the same passphrase opened `vlt.keycopy.age`, which then reads them), `ChangePassphrase` refuses with it, unchanged, no upgrade runs, and `vlt.keycopy.age` is left alone. The UI says so after unlocking ("Some secrets can't be read"): if an older copy changed the passphrase, the one from before reads everything; if that is the passphrase just used, `vlt.retired.age` is missing, or a secret is on a key the upgrade didn't replace, and vlt's log names the file;
  - a passphrase that `vlt.age` refuses is tried on `vlt.keycopy.age` only when the two files differ (`openKeyCopy`), so a wrong passphrase normally costs one scrypt. The passphrase from before the older copy's change opens it, and the Store reads with both keys. It can't open `vlt.age`, so it only assumes that the X25519 key there is the retired one (`oldKeyUnverified`): it saves nothing (`errRestorePending`) until the upgrade is back, and, holding the lock, writes the new key back, under that passphrase, only if the retired key unwraps the header of every secret file with an X25519 stanza (`unreadableToRetired`, `crypto.Unwraps`; the body isn't read, so a file damaged after its header doesn't block it). A file it can't unwrap means `vlt.age` may hold another key, with secrets on it: the upgrade is reported undone, and the log names the file. A check that can't be made (a listing or read error) is retried at a later unlock, not reported as undone; a cancelled unlock stops it. Once the upgrade is back, the Store saves again (`oldKeyUnverified` is cleared). When `vlt.age` opens with the passphrase and holds the retired key (`holdKeyCopy`), no such check is made: a secret on a key in neither file (another vault's) doesn't stop the upgrade being put back. Without `vlt.retired.age`, `vlt.age` is the only file holding the old key, so the Store reads only the new key's secrets, refuses saves (`ErrUpgradeUndone`, from `seal`), reports the upgrade undone, and leaves `vlt.age` alone.

  `ChangePassphrase`, in a Store holding the post-quantum key, moves `vlt.keycopy.age` to the new passphrase before replacing `vlt.age` (`moveKeyCopy`), and puts it back if `vlt.age` can't be replaced (`unmoveKeyCopy`; if that fails too, the change is reported as maybe changed). One that can't be moved refuses the change, unchanged; removing it would give up the way back from an older copy's write. A change cut short between the two files leaves the new passphrase opening `vlt.keycopy.age`, so the next unlock with it finishes the change, and the old passphrase can't open that file to undo it. A Store still on the X25519 key refuses to change the passphrase while a key copy exists (`errUpgradeUnderway`): it is another copy's upgrade, under way or stopped, and the key copy's passphrase would undo the change. After replacing `vlt.age` it looks for a key copy again: any answer but "not found" (one is there, as when another copy committed an upgrade at the same moment, or the check failed) is reported as `ErrUpgradedMeanwhile`, maybe changed, never as done. The settings screen then says to lock the vault, unlock it with the current passphrase and change the passphrase again, and, if the current passphrase is refused, that the change was made. `CopyTo` copies the key copy just before `vlt.age`, after reading `vlt.age`, so a passphrase change made in between leaves the copy on the newer passphrase; `Exists` and `hasVaultMarker` know it, and `ZeroKey` zeroes the key read from it. `Create` and format-1 migrations write none. A normal unlock still costs one scrypt; an unlock that finds the old key put back, and a recovery, cost two.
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

The fourth version (commit 4e12aef), which the user chose over that advice alone, kept the new key in `vlt.unconfirmed.age` until a later unlock, holding the lock at least an hour after the commit, found it still in `vlt.age` and removed it (`confirmUpgrade`, `confirmAfter`, and the commit time as `upgraded` in `vlt.json`). Its tests (`unconfirmed_internal_test.go`, now `keycopy_internal_test.go`) covered: the key kept until an unlock an hour later; an upgrade an older copy undid, put back with the same passphrase, and read but left for later while open elsewhere; one undone by an older copy's passphrase change, reported and recovered with the passphrase from before; a wrong passphrase still wrong; an upgrade stopped after keeping its keys, finished with that key; an X25519 key the upgrade didn't retire, left alone; a passphrase change, a move and `Exists` with the file; no write-back over a `vlt.age` changed since unlock; and a commit abandoned if the file is replaced just before. Quitting older copies before upgrading stays good practice, no longer the only safeguard.

A fourth round of code and tests reviews, of 4e12aef, confirmed four bugs, fixed in f545684:
- `ChangePassphrase` in a Store still on the X25519 key overwrote another copy's `vlt.unconfirmed.age`, the only file holding a key that copy had just committed;
- the old passphrase could still open `vlt.unconfirmed.age` after a passphrase change (when the file couldn't be moved or removed, or after a crash between the two writes), and unlocking with it undid the change;
- a Store unlocked with the passphrase from before an older copy's change, without `vlt.retired.age`, saved with the post-quantum key while `vlt.age` held the X25519 key, so copies holding that key couldn't read those saves;
- an upgrade whose time wasn't recorded in `vlt.json` (its marker write failed) was confirmed at the very next unlock.

f545684 also keeps `vlt.unconfirmed.age` after a failed swap of `vlt.age` at the commit, in case the write landed (a plausible concern the review raised), writes a lost `vlt.retired.age` again when an undone upgrade is put back, logs an unreadable `vlt.unconfirmed.age` instead of failing `Open`, and no longer assumes a passphrase change in the undone-upgrade message (`ErrUpgradeUndone` and the dialog). The reviews' tests, adapted, went into `unconfirmed_passphrase_internal_test.go`, `unconfirmed_races_internal_test.go`, `unconfirmed_internal_test.go` (since renamed `keycopy_*`) and, for the dialog, `internal/ui/undone_internal_test.go`. Known limits the review raised: `confirmAfter` was a heuristic between two computers' clocks, and an older copy's write landing inside `restoreUpgrade` is overwritten, as above.

A fifth round, the re-review of f545684, found three more bugs:
- a passphrase change after a commit whose key swap failed let the old passphrase undo it;
- recovering with the earlier passphrase while `vlt.retired.age` was lost overwrote `vlt.age`, the only file holding the old key, losing the secrets an older copy had saved with it;
- an upgrade abandoned under a misleading lock overwrote another copy's retired key.

It also found that removing the file after an hour still lost the new key to an older copy paused mid-write, or to clocks set apart. The fifth version (commit 0303efc) renames `vlt.unconfirmed.age` to `vlt.keycopy.age` and keeps it for good; the commit time in `vlt.json` (`upgraded`), `confirmAfter` and `confirmUpgrade` are gone. It writes the key copy, exclusively, before the retired key; removes it after a key swap that surely failed and keeps it after one that may have landed; refuses a passphrase change in a Store on the X25519 key while a key copy exists; leaves `vlt.age` alone, refusing saves, when recovering without `vlt.retired.age`; tries the key copy on a wrong passphrase only when it differs from `vlt.age`; and copies it just before `vlt.age` in `CopyTo`. The test files are renamed `keycopy_*_internal_test.go`, with `keycopy_faults_internal_test.go` and `keycopy_review_internal_test.go` (since renamed `keycopy_commit_internal_test.go`) from the re-reviews. The remaining stated limit is an older copy's write landing between an unlock's check of `vlt.age` and its write of the new key, which is overwritten (no secret lost; a passphrase that copy set is replaced).

A sixth round, the code and tests reviews of 0303efc, confirmed three bugs, fixed in ac48ac5:
- an upgrade abandoned under a misleading lock removed its key copy after another copy had put that key in `vlt.age` (taking the key copy for an undone upgrade's), leaving no key copy; the abandon now keeps it then, and putting an upgrade back writes a key copy removed meanwhile again;
- recovering with the passphrase from before an older copy's change could overwrite `vlt.age` when it held an X25519 key other than the retired one, with secrets on it; that Store can't open `vlt.age`, so it now saves nothing until the upgrade is back, and puts it back only if the retired key reads every X25519 secret, reporting the upgrade undone otherwise;
- a passphrase change on the X25519 key could report success over an upgrade another copy committed at the same moment; it now checks for a key copy after replacing `vlt.age` and reports the change as maybe changed.

ac48ac5 also refuses, unchanged, a passphrase change whose key copy can't be moved to the new passphrase, instead of removing the key copy. The tests review found seven surviving mutants (in the retired-key mismatch in `holdKeyCopy`, `seal` saving with the key in `vlt.age` on an undone X25519 Store, `CopyTo` reading `vlt.age` before the key copy, `resumable` comparing the key copy, `hasVaultMarker`, and an unreadable key copy on an X25519 vault), now killed by new tests; tests left from the hour-based design were removed. The test files are `keycopy_internal_test.go`, `keycopy_passphrase_internal_test.go`, `keycopy_races_internal_test.go`, `keycopy_commit_internal_test.go`, `keycopy_faults_internal_test.go`, `keycopy_copies_internal_test.go` and `keycopy_layout_internal_test.go`.

A seventh round, the code and tests reviews of ac48ac5, confirmed three bugs, fixed in e6dd2c3:
- one X25519 secret damaged after its header blocked putting an upgrade back at every unlock with the earlier passphrase, and the dialog blamed a missing `vlt.retired.age`; the check now only needs the retired key to unwrap each X25519 file's header (new `crypto.Unwraps`), names a file that blocks it in the log, retries at a later unlock a check that can't be made, and stops on a cancelled unlock; the dialog names both causes and points to the log;
- an upgrade abandoning its commit could remove its key copy just after another copy put that key in `vlt.age`; it now checks again and writes the key copy back;
- a passphrase change on the X25519 key took a failed check for the key copy as "no key copy" and could report success; any answer but "not found" is now `ErrUpgradedMeanwhile` (maybe changed), which the settings screen explains.

The tests review found six surviving mutants, now killed by `keycopy_guards_internal_test.go` (70d0466); `keycopy_restore_internal_test.go` covers the fixes. 70d0466 also makes the race tests fail if their interleaving never ran, and clears `oldKeyUnverified` once the upgrade is put back.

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
- [x] A copy of the upgrade's key is kept for good in `vlt.keycopy.age`; an older copy putting the old key back is undone with the same passphrase, and, after an older copy's passphrase change, reported and recovered with the passphrase from before (`TestUpgrade_KeepsACopyOfTheNewKeyForGood`, `TestOpen_RecoversAnUpgradeAnOlderCopyUndidWithTheSamePassphrase`, `TestOpen_ReadsAnUndoneUpgradeWhileOpenElsewhereAndWritesWithTheKeyInVltAge`, `TestOpen_AnUpgradeUndoneByAnOlderCopysPassphraseChangeIsReportedAndKept`, `TestOpen_AnUpgradeStoppedAfterKeepingItsKeysIsFinishedWithThatKey`, `TestOpen_AnUndoneUpgradeWithAnotherOldKeyIsLeftAlone`, `TestOpen_DoesntPutAnUpgradeBackOverAVltAgeThatChangedSinceUnlock`, `TestCopyTo_CarriesTheKeyCopy`, `TestExists_AFolderHoldingOnlyAKeyCopyIsAVault`)
- [x] A wrong passphrase costs one scrypt with a key copy (`TestOpen_AWrongPassphraseCostsOneScryptWithAKeyCopy`)
- [x] A passphrase change moves the key copy first, only in a Store on the post-quantum key, puts it back or is refused when it must, and a change cut short is finished by the new passphrase; a Store on the old key refuses while a key copy exists (`TestChangePassphrase_MovesTheKeyCopyToTheNewPassphrase`, `TestChangePassphrase_TheOldPassphraseNoLongerOpensTheKeyCopy`, `TestChangePassphrase_ThatCantReplaceVltAgeLeavesNeitherFileOnTheNewPassphrase`, `TestChangePassphrase_IsRefusedWhenTheKeyCopyCantBeMovedOrRemoved`, `TestChangePassphrase_OnTheOldKeyLeavesAnotherCopysKeyCopyAlone`, `TestChangePassphrase_AnUncertainKeySwapNeverLetsTheOldPassphraseUndoIt`, `TestChangePassphrase_AnUncertainMoveOfTheKeyCopyKeepsIt`, `TestChangePassphrase_AKeyCopyThatCantBePutBackMakesTheChangeUncertain`, `TestChangePassphrase_OnAVaultWithoutAKeyCopyWritesNone`, `TestChangePassphrase_AfterACommitThatMayHaveFailedTheOldPassphraseOpensNothing`, `TestOpen_FinishesAPassphraseChangeCutShortBetweenItsTwoFiles`)
- [x] A lost retired key is kept again when the upgrade is put back, and never at the cost of the old key in `vlt.age`; recovery without it refuses saves (`TestOpen_RecoversAnUndoneUpgradeWhoseRetiredKeyWasLost`, `TestOpen_DoesntPutBackAnUpgradeWhoseLostRetiredKeyCantBeWrittenAgain`, `TestOpen_RecoveringWithTheEarlierPassphraseKeepsTheOldKeyWhenTheRetiredFileIsLost`, `TestOpen_RefusesSavesItCouldntMakeReadableToTheKeyInVltAge`, `TestGet_SaysTheUpgradeWasUndoneForASecretOnTheOldKeyItCantRead`)
- [x] A key swap that may have failed keeps the key copy, one that surely failed removes it, and an abandoned commit never touches another upgrade's keys (`TestUpgrade_AKeySwapThatMayHaveFailedKeepsTheNewKeyForTheNextUnlock`, `TestUpgrade_AKeySwapThatSurelyFailedLeavesNoKeyCopyToBlockAPassphraseChange`, `TestUpgrade_AnAbandonedCommitLeavesNoKeyCopy`, `TestUpgrade_AbandonsItsCommitIfTheKeyCopyIsReplacedJustBefore`, `TestUpgrade_AnAbandonedCommitDoesntReplaceTheOldKeyAnotherCopysUpgradeKept`)
- [x] The undone-upgrade dialog explains the recovery (`TestApp_UnlockingAVaultWhoseUpgradeWasUndoneExplainsHowToRecover`, `TestApp_UnlockingAnOrdinaryVaultShowsNoUndoneUpgradeDialog`)
- [x] Independent verification of the fourth version: code and tests reviews of 4e12aef; their four confirmed bugs fixed in f545684
- [x] Re-review of f545684: three more bugs and the paused-copy and clock weakness, fixed by the fifth version (0303efc)
- [x] Review of the fifth version (0303efc): three confirmed bugs and seven surviving mutants, fixed and covered in ac48ac5
- [x] An abandoned commit keeps a key copy another copy put in `vlt.age`, and putting an upgrade back writes a removed key copy again; recovering with the earlier passphrase saves nothing until the upgrade is back and never overwrites another X25519 key; a passphrase change on the old key never reports success over an upgrade committed meanwhile, and one whose key copy can't be rewrapped is refused (`TestUpgrade_AnAbandonedCommitKeepsTheKeyCopyAnotherCopyPutInVltAge`, `TestOpen_PuttingAnUpgradeBackKeepsAKeyCopyRemovedMeanwhile`, `TestOpen_RecoveringWithTheEarlierPassphraseDoesntOverwriteAnotherX25519Key`, `TestOpen_WithTheEarlierPassphraseSavesNothingUntilTheUpgradeIsBack`, `TestOpen_LeavesVltAgeAloneWhenTheRetiredKeyIsntTheKeyCopys`, `TestChangePassphrase_OnTheOldKeyNeverReturnsNilOverAnUpgradeCommittedMeanwhile`, `TestChangePassphrase_IsRefusedWhenTheKeyCopyCantBeRewrapped`)
- [x] The surviving mutants (`TestCreate_AStoreOnAnUndoneUpgradesKeySavesWithTheKeyInVltAge`, `TestOpen_AnX25519VaultWithAnUnreadableKeyCopyUnlocksAndLeavesBothFiles`, `TestCopyTo_APassphraseChangeMidCopyIsNeverUndoneByTheOldPassphrase`, `TestCopyTo_RefusesADestinationHoldingAnotherVaultsKeyCopy`, `TestContents_SkipsAVaultInsideTheVaultMarkedOnlyByItsKeyCopy`)
- [x] Independent verification of the sixth version (ac48ac5): code and tests reviews; three confirmed bugs and six surviving mutants, fixed and covered in e6dd2c3 and 70d0466
- [x] A damaged secret doesn't stop the upgrade being put back; an abandoned commit keeps a key copy whose key another copy put in `vlt.age` just after the check; a passphrase change on the old key that can't check for a key copy is maybe changed (`TestOpen_ADamagedFileDoesntStopTheUpgradeBeingPutBackForever`, `TestUpgrade_AnAbandonedCommitKeepsTheKeyCopyWhenAnotherCopyPutsItInVltAgeAfterTheCheck`, `TestChangePassphrase_OnTheOldKeyIsUncertainWhenTheKeyCopyCantBeStated`, `TestUnwraps_ChecksTheHeaderOnly`)
- [x] The surviving mutants (`TestOpen_WithTheEarlierPassphraseSavesOnceTheUpgradeIsBack`, `TestOpen_WithTheEarlierPassphraseReportsTheUpgradeUndoneOverAnotherX25519Key`, `TestOpen_WithTheEarlierPassphraseDoesntPutTheUpgradeBackOverSecretsItCouldntCheck`, `TestOpen_PutsAVerifiedUpgradeBackDespiteASecretOnAForeignX25519Key`, `TestChangePassphrase_OnTheOldKeyReportsMaybeChangedOverAnUpgradeCommittedMeanwhile`)
- [ ] Independent verification of the seventh version (e6dd2c3 and 70d0466)
- [ ] Merged (held for the user's decision)

## Related
- [[ADR-003 Post-quantum vault key]]
- [[ADR-001 Scrypt-wrapped X25519 identity]]
- [[F01 Scrypt-wrapped identity]]
- [[F26 Vault lock file]]
- [[F49 Store owns its lock file]]
- [[Roadmap]]
