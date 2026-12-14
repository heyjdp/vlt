# vlt

vlt is a desktop secret manager: one person keeps passwords, logins and files in an encrypted vault on their computer or on their own server.

## Vault and its contents

**Vault**:
The folder that holds a person's encrypted secrets and their vault key, on this computer or on a server.
_Avoid_: database, store (in user-facing text), repository

**Vault key**:
The random key every secret is encrypted to; it is itself encrypted to the passphrase. It is post-quantum: a copy of the vault taken today is meant to stay unreadable to a future quantum computer. Format-2 vaults (vlt 0.1 to 0.3) have an X25519 one, which is not, until their format upgrade. After the upgrade the old key is kept, protected by the new one, so that secrets still encrypted to it stay readable.
_Avoid_: identity, master key

**Format upgrade**:
Rewriting an older vault, once, when it is unlocked, into the current format. A format-1 vault (secrets encrypted directly to the passphrase) is migrated: it gets a vault key, and a migration that fails stops the unlock. A format-2 vault is upgraded: it gets a post-quantum vault key, which replaces the old one before any secret is rewritten, so an upgrade that stops or fails leaves every secret readable and is made again at a later unlock. The upgrade waits while the vault is open elsewhere, when its lock can't be taken, and after a format-1 migration (until the next unlock). A copy of its new key is kept for good, as the key copy.
_Avoid_: conversion, update (that is a new version of vlt)

**Retired key**:
The vault key a format-2 vault had before its format upgrade, kept, encrypted to the new vault key, so that secrets still encrypted to it stay readable.
_Avoid_: kept key, previous key

**Key copy**:
A second copy of the vault key, protected by the passphrase, that a vault upgraded from format 2 keeps for good. Older versions of vlt never write it, so if one of them puts the retired key back, vlt can put the vault key back; if that older copy also changed the passphrase, the passphrase from before the change opens the key copy and gets everything back.
_Avoid_: unconfirmed key, backup key, spare key

**Passphrase**:
What the person chooses when creating a vault and types to unlock it; vlt never stores or keeps it.
_Avoid_: password (that is a kind of secret), master password

**Secret**:
One named, encrypted item in a vault: a password, a record or a file. Within a group, names that differ only in case or punctuation ("GitHub Key", "github-key") belong to the same secret, so a second one can't be added beside it.
_Avoid_: entry, item, credential

**Record**:
A secret for signing in to a site: URL, username, password and, optionally, a TOTP secret.
_Avoid_: login, account

**Group**:
A named collection of secrets inside a vault, such as "Work" or "Personal". Its name is kept as typed; names that differ only in case or punctuation ("Personal Finance", "personal-finance") are the same group.
_Avoid_: category, folder (for the group itself; it is stored as one)

**One-time code**:
The short-lived code made from a record's TOTP secret, as an authenticator app shows it.
_Avoid_: OTP, token, 2FA code

## Using a vault

**Session**:
The time between unlocking a vault and locking it, during which its secrets can be read.
_Avoid_: login, connection

**Unlock / Lock**:
Starting and ending a session. Locking forgets the vault key and the shown secrets; it happens on request, after inactivity (auto-lock) or on quit.
_Avoid_: log in/out; "close" for the session

**Open**:
To choose a vault to use, or, of another copy of vlt, to have it unlocked ("open elsewhere").
_Avoid_: using it to mean unlock

**Auto-lock**:
Locking that happens by itself after a period without input, usually preceded by a warning. It is held off during a vault change.
_Avoid_: timeout (on its own), sleep

**Vault change**:
A change to the whole vault: changing its passphrase, moving it, or switching to another. One runs at a time, the auto-lock waits for it, and the vault locks once it has taken effect. A passphrase change's outcome is changed, not changed, or, when vlt can't tell, "may or may not have been saved", and is told even if the vault locked first.
_Avoid_: migration (that is the format upgrade), operation (on its own)

**Open elsewhere**:
A vault another copy of vlt has unlocked, as recorded in its lock file; vlt asks before showing it, unless that copy was on this computer and has stopped running.
_Avoid_: locked (that means the session ended), in use

**Lock file**:
The plain-text note in a vault saying which copy of vlt has it unlocked. It warns; it never keeps anyone out.
_Avoid_: mutex; "lock" on its own in user-facing text

**Waiting vault**:
A vault opened with the passphrase but not yet shown, while the person decides whether to go on although it is open elsewhere; no session has started.
_Avoid_: pending store (in user-facing text)

**Vault location**:
Where a vault is: a folder on this computer, or a folder on a server. A location chosen is only tried until a vault there is unlocked or created; then it is remembered, and vlt starts there next time.
_Avoid_: vault path (a location may be on a server)

**Recent vaults**:
The last few vault locations where a vault was unlocked or created, other than the current one, offered in the start screens' location box so a person can go back to one without typing it.
_Avoid_: history, favourites, bookmarks
