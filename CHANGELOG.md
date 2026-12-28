# Changelog

All notable changes to vlt are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Releases use [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.5.1] - 2026-12-28

### Changed
- Built with Fyne 2.8.5 (was 2.8.4). It fixes a flaw in Windows notifications that could run PowerShell code (GHSA-558x-h934-5rwc); vlt sends no notifications, so it was not exposed.
- The macOS package is built on macOS 26 (was macOS 15). It still runs on macOS 13 or later.

### Fixed
- Importing a file no longer runs at the same time as saving or deleting a secret, or another import. Like a second save or delete, an import (or replacing a secret with an imported file) asked for while one of them runs is refused, and the status bar says "Please wait for the current operation to finish"; choose the file again once it has. A save or delete asked for while an import runs is refused the same way.

## [0.5.0] - 2026-12-14

### Added
- **Open another vault from the start screens.** The unlock and create screens have a box, *Open another vault*, for a folder or a server location (`user@host:/path`), with *Open*. When the vault can't be read or its server can't be reached, the error screen has the same box, *Vault location*, filled in with the location that failed, so a server whose address changed can be corrected there. On the unlock and error screens a folder button fills the box (the create screen's *Open Existing Vault…* already browses). When there are recent vaults, the box has a drop-down of them: the last three vaults opened other than the current one, on this computer or on a server. Choosing one fills the box; *Open* (or Enter) opens it. A folder must be a full path; `~` stands for your home folder. A location is remembered only once a vault there is unlocked or created, so a mistyped one never appears. None of this is shown while `VLT_VAULT_DIR` sets the location.

### Changed
- Built with age 1.4.0 (was 1.3.2) and Fyne 2.8.4 (was 2.8.3). age 1.4.0 deprecates making X25519 keys; vlt has made post-quantum vault keys since 0.4.0 and still reads vaults made with X25519 keys.

## [0.4.2] - 2026-12-14

### Security
- Built with the go1.27.5 toolchain, which fixes four vulnerabilities in the Go standard library that vlt's code can reach: three in `net/http` (GO-2026-7049, GO-2026-7051 and GO-2026-7052, used by the update check) and one in `encoding/json` (GO-2026-7038). `golang.org/x/net` is updated to v0.64.0, which fixes GO-2026-7051 and GO-2026-7052 there too, with the `golang.org/x` modules it needs (`crypto`, `sys`, `term`, `text`).
- `github.com/pkg/sftp` is updated to v1.13.13, which fixes GO-2026-7077. vlt doesn't call the affected code.

## [0.4.1] - 2026-12-04

### Changed
- Built with Fyne 2.8.3 (was 2.8.2).

## [0.4.0] - 2026-12-03

### Security
- **Post-quantum vault key.** New vaults get a post-quantum vault key, age's hybrid ML-KEM-768 + X25519 key, and secrets are encrypted to it. Secrets in older vaults were encrypted to a plain X25519 key, which a future quantum computer could break, so a copy of the vault taken today (from a server, a backup or a shared folder) could be read later. See [age's notice](https://age-encryption.org/pq-warning). The passphrase protection of `vlt.age` (scrypt) is already post-quantum and is unchanged, as is the unlock cost: one scrypt.
- Unlocking a vault made by vlt 0.1 to 0.3 upgrades it, once: a new key replaces the old one in `vlt.age`, then every secret is re-encrypted to it. The old key is kept in a new file, `vlt.retired.age`, encrypted to the new key, so a secret still encrypted to the old key stays readable: one an older copy of vlt saves while it has the vault open, or one the upgrade couldn't rewrite. Saving such a secret again moves it to the new key. No secret is encrypted to the new key until it has replaced the old one, so an upgrade that stops or fails leaves every secret readable and never stops the vault opening; a later unlock upgrades it again, or rewrites the secrets left. In the copy that upgrades, *Change Passphrase* and *Move Vault* work throughout. If another copy of vlt has the vault open, the upgrade waits until a later unlock; it also waits for the next unlock after finishing a migration that vlt 0.1 to 0.3 began. A passphrase change now refuses, changing nothing, if another copy of vlt replaced `vlt.age` while it was being made. Upgrading can't protect copies of the vault taken before it; if an old vault was somewhere you don't trust, change the passwords that matter.
- **An upgrade an older copy of vlt undoes can be put back.** An older copy (0.1 to 0.3) that is in the middle of writing `vlt.age` when this version commits the new key (finishing a migration that spans two of this version's unlocks, or changing the passphrase without holding the lock, in the few seconds of the commit, or later if it was paused mid-write) can put its old key back. So an upgraded vault keeps a copy of the new key, encrypted to the passphrase, for good, in a new file, `vlt.keycopy.age`, which older versions never write; an upgrade that stops after writing it (even one whose replacing of `vlt.age` failed) is finished by the next unlock, except one that stopped because another copy changed the passphrase first, which removes it so that the replaced passphrase can't undo that change. A key copy left empty or cut short is replaced at the next upgrade. An unlock that finds the old key put back reads every secret and, if no other copy has the vault open, puts the new key back; until it has, *Change Passphrase* is refused, changing nothing. If the old key is missing from `vlt.retired.age` (lost or damaged), it is kept there again; if `vlt.age` holds an old key other than the one the upgrade replaced, vlt leaves it and says so. If the older copy also changed the passphrase, the vault opens with the new passphrase but says that some secrets can't be read with it, and refuses *Change Passphrase*; unlocking with the passphrase from before that change reads every secret and, once no other copy has the vault open, returns the vault to that passphrase; until then it saves nothing. If `vlt.retired.age` is missing there, vlt says to restore it from a backup. It doesn't put the upgrade back if a secret is on an old key other than the one the upgrade replaced: it then says the upgrade was undone, names the file, and says how to copy that secret out, or to move the file out of the vault folder if it isn't one of this vault's secrets. A passphrase change made with this version also moves `vlt.keycopy.age` to the new passphrase, first, so that a change cut short is finished by the next unlock with the new passphrase; if it can't, it refuses, changing nothing. A copy that hasn't upgraded yet refuses to change the passphrase while another copy's upgrade has left a key copy, and if another copy upgrades at the same moment, or it can't tell, says the change may or may not have been made, and what to do: unlock with the current passphrase (locking first if the vault is open) and change it again, or use the new one if the current one is refused. *Move Vault* copies the file. If an older copy writes `vlt.age` just as an unlock puts the new key back, its write is overwritten: no secret is lost, but a passphrase it set is replaced. Quitting older copies of vlt, on every computer that uses the vault, before unlocking it with this version is still the best way to avoid all this.

### Changed
- The vault format is now 3 (`vlt.json`). vlt 0.3 and earlier can't open an upgraded vault; they say "vault format is newer than this version of vlt supports". Nor can they open one whose upgrade has started but not finished, or stopped part-way, until this version unlocks it again; they change nothing. A copy of any version that already had the vault open when another copy upgraded it (an older version, or one opened with *Open Anyway*) can't change the passphrase until it unlocks the vault again. If a copy of vlt 0.3 or earlier that had the vault open before the upgrade moves it, it leaves `vlt.retired.age` behind, so at the new place a secret still encrypted to the old key can't be read, and vlt says to copy that file over. A move to another folder that vlt 0.3 left unfinished can't be finished after the upgrade; delete that folder and move again.

## [0.3.0] - 2026-11-12

### Security
- vlt refuses to open a passphrase-protected file (`vlt.age`, or a secret file in an older vault being upgraded) that demands more passphrase-hashing work than vlt ever uses (more than 2^20; vlt writes 2^18), and says so. Anyone who can change the vault's files, such as a server or a shared folder, could otherwise make every unlock use gigabytes of memory and take many seconds.
- Built with the go1.27.4 toolchain, which fixes GO-2026-6859 in `net/http` (used by the update check).
- Exported files are readable only by you on macOS, Linux and OpenBSD (mode 0600). They were created with your default permissions, usually readable by every user of the computer, so an exported SSH or TLS key was exposed (and ssh refuses a key others can read). The export is written to a new file and renamed into place, so nobody who opened the file the save dialog created can read it through that, and a symlink at the path is replaced rather than written through. On Windows the folder's permissions still apply.
- An exported file's decoded contents are wiped from memory if the vault locks just as decoding finishes; they were left for the garbage collector to reclaim.
- A secret file is only accepted at the path its own name and group give, and only if it holds a named secret of a known type. Whoever can write the vault's files (a server, a shared folder) could otherwise copy one secret's file over another's, or into another group, and vlt would open it there. Such files, like damaged ones, fail to open and are left out of the list, which now counts them under it; *Details…* names them (before, only the log knew).

### Changed
- Built with Fyne 2.8.2 (was 2.7.3) and age 1.3.2 (was 1.3.1). Building on Linux now also needs `libwayland-dev`.
- Error messages no longer show internal prefixes such as "store.CopyTo" or "store.Update: write:". Each says what couldn't be done and why in plain words ("Couldn't move the vault: can't create the folder /Volumes/usb/vault: permission denied"), keeping the file's path (for a vault on a server too) and what the server said.
- Saving a secret whose file another copy of vlt has since given to a differently named secret now names that secret.
- The auto-lock and clipboard sliders in Settings take effect when you let go of them (or on a tap or key press), not while dragging.
- CI runs the tests on macOS and Windows too, not only on Linux, in a random order; before, those systems were only built.
- CI checks its own workflow with actionlint and zizmor, and the packaging scripts with shellcheck, on every push and pull request; before, these ran only by hand or in a local hook. The packages are built only once they pass.

### Fixed
- On Windows, a file given as the vault location was taken for an empty folder: vlt offered to create a vault there, and creating it then failed. It now shows the error screen saying the location is a file, not a folder, on every system (macOS and Linux showed the error screen, with "not a directory").
- When the vault can't be listed (a lost connection, a permission problem), the list now says why and offers *Retry*; it used to look empty.
- A server vault whose folder has `#`, `?` or `%` in its name, given as an `ssh://` location (with a port or a one-letter host), was saved unescaped, so vlt could not open it again. Locations are now saved in a form that reads back as themselves, including folders with leading or trailing spaces, `@[` in the path, or a folder named `~` at the server's root.
- A host that isn't an IPv6 address but holds a colon (`[:]:vault`), or a stray `]` in a host name, was accepted; both are now refused, as is a server folder name with a control character (a NUL would make the server use another folder).
- `host:~//vault` and `ssh://host/~//vault` named `/vault` at the server's root instead of `vault` in your home directory. `SSH://` is now read like `ssh://`.
- A dropped connection or a disk error while reading another copy's `vlt.lock` was reported as "Vault Already Open", and *Open Anyway* then met the same fault. A dropped connection is now retried, and an error that persists is treated like a failure to write the lock: logged, and the vault opens without recording that it is open. A lock file that is damaged, or that you may not read, still counts as open elsewhere.
- Settings no longer offers to switch to, or move to, the current vault when its location is written another way (an unescaped space in an `ssh://` location saved by an older version, say).
- A vault location set by `VLT_VAULT_DIR`, or saved by an older version, is shown in the form vlt saves (`me@nas:/srv/vault` for `ssh://me@nas/srv/vault`), like one chosen in Settings, and the error screen no longer offers *Use the Vault on This Computer* when the location already is that vault, written another way.
- Moving a vault that has another vault in a folder inside it (a backup copy, say) copied that vault's key file into the new location without the rest of it, as if it were a secret. The vault inside is now left where it is.
- A vault kept in a folder inside your vault is no longer counted under the list as a secret file that couldn't be read.
- On Windows, a folder chosen with *Browse…* (Settings) or *Open Existing Vault…* was written with forward slashes (`C:/Users/me/vault`); it now uses the usual backslashes, as does the path in an error about a failed export.
- Importing a file whose name is taken by a secret file that can't be read now says so and suggests renaming the file; it showed a decryption error.
- *Move Vault* could be started again while the vault was still being copied, and *Switch Vault* or *Change Passphrase* could run in the middle of a copy, leaving a half-copied vault, or a copy with the old passphrase's key. While one of the three runs, the others now wait: the button is disabled and the status bar asks you to wait.
- A move that stopped part-way (the vault locked, or the connection dropped) left the new folder with the vault key and only some secrets, so switching there opened what looked like the vault with secrets missing, and moving there again said "vault already exists". The vault key is now copied last: an unfinished copy has none, and unlocking it says so. Moving the vault to the same place again finishes the copy, without copying again what is already there. If the vault changed since, vlt says so and asks you to delete that folder and move again (it used to say "vault already exists"), and a vault another copy of vlt creates there meanwhile is never overwritten.
- The auto-lock no longer cuts off *Move Vault* or *Change Passphrase*. A move to a server can take longer than the auto-lock timeout without any input, and a passphrase change cut off while saving could take effect without telling you. While either runs, the auto-lock now waits (for up to an hour without input) and then counts down in full; *Lock* still locks at once. If you lock while the passphrase is being changed, vlt now tells you afterwards whether it changed.
- A passphrase change for a vault on a server that lost its connection was reported as failed, though the server may have saved it, so the passphrase you thought current could then be refused. When the connection drops after vlt has asked the server to put the new key in place, vlt now says the change may or may not have been saved, and to try the new passphrase if the current one is refused; a connection lost before then, or a server that can't be reached, is reported as a failed change (the current passphrase still works).
- A passphrase change on this computer whose folder could not be synced after the new key was put in place was reported as failed, though the new key may have been saved. It is now reported as possibly saved, like a server change whose connection dropped.
- Locking a vault in a network folder (SMB, NFS and the like) that had stopped answering froze the window, since vlt removed its lock file before going on. The vault key is still forgotten at once, and the lock file is now removed in the background. A removal that finishes late no longer deletes the lock of a copy of vlt that has opened the vault since (on another computer, or the next unlock here), so that copy is still reported as open elsewhere. Quitting just as an unanswered "Vault Already Open" question times out, or while *Open Anyway* takes the lock over, now waits for the lock to be released, and the vault being taken over is locked at once by the auto-lock or quitting.
- Locking during *Change Passphrase* froze the window, and kept the vault key in memory, for as long as the new passphrase took to process (a second or more). The vault now locks at once, and the interrupted change is reported as not made.

## [0.2.0] - 2026-11-02

### Added
- **One-time codes.** A record with a TOTP secret shows its current code, the seconds until it changes, and *Copy Code*, like an authenticator app. The secret can be the base32 text a site shows or the whole `otpauth://totp/…` link from its QR code (6–8 digits, a period of 1–300 s, SHA-1, SHA-256 or SHA-512); HOTP and Steam Guard links are refused. A new or changed TOTP secret that can't be read is refused when saving. The TOTP secret lives in the vault with the password, so whoever unlocks the vault has both factors.
- **Check for updates.** *Help → Check for Updates…* (and *Check Now* in Settings) asks GitHub for the latest release and, if it is newer than this build, shows its notes with *Open Release Page*. A Settings option, off by default, checks when vlt starts and, once the vault is unlocked, tells you once about each new release. vlt never downloads or installs anything itself. The README has a new *Updating vlt* section.

### Security
- Dependabot proposes Go module and GitHub Actions updates weekly (each release at least 7 days old), and CI also runs `govulncheck` every Monday, so a newly published vulnerability is reported without a push.

### Fixed
- Builds report their version from the nearest `vX.Y.Z` tag only, so another tag can't make a release build look like a development build.

### Changed
- A GitHub release's notes are now its `CHANGELOG.md` section (they were GitHub's generated list of changes), and a release tag without a dated changelog section fails CI before anything is packaged or published. The README has a *Releasing* checklist.
- The license is now BSD 3-Clause (it was MIT). Like MIT, it disclaims all warranty and liability; it also forbids using the copyright holder's name to endorse derived products. Copies of 0.1.0 remain available under MIT.
- The module path is `github.com/heyjdp/vlt` and the app ID `io.github.heyjdp.vlt` (they were the placeholders `github.com/yourorg/vlt` and `io.yourorg.vlt`). Fyne keeps settings per app ID, so on its first start vlt carries the vault location, auto-lock timeout and clipboard TTL over from 0.1.0's settings file. On macOS the app's bundle ID changes too. (Gatekeeper asks once more, *Open Anyway*, as it does for every new download.)

## [0.1.0] - 2026-10-29

### Added
- **An About dialog**, from the *About* button in the status bar (on every screen, locked or not) and the *About* menu item (*vlt → About vlt* on macOS, *Help → About* elsewhere). It shows the version, commit, platform and Go and Fyne versions, with *Copy Details* and *Report a Bug…* (a new GitHub issue with the details filled in). The details hold no secrets, paths or names.
- **Vaults on an SSH server.** A vault location can be a folder on a server, as `[user@]host:path` or `ssh://[user@]host[:port]/path`, in Settings (Move, Switch), on the create screen (*Use a Vault on a Server…*) and in `VLT_VAULT_DIR`. vlt speaks SFTP over the system's `ssh` client, so `~/.ssh/config`, keys, `ssh-agent` and `known_hosts` apply. Writes stay atomic, and creating a secret still never overwrites one. Secrets and the vault key are encrypted before they are sent; `vlt.json` and `vlt.lock` are plain text. If the server can't be reached when vlt checks the location, it shows the error with *Retry* and (unless `VLT_VAULT_DIR` sets the location) *Use the Vault on This Computer*.
- **A lock file, `vlt.lock`,** records who has a vault open. Unlocking a vault that another copy of vlt has open shows who and since when, and asks before going on. A lock left by a crashed copy on the same computer is taken over automatically. Quitting releases the lock, and an unanswered question closes the vault after the auto-lock timeout.
- The unlock screen names the vault it unlocks, and the status bar names the server of a remote vault.
- A create-vault screen, shown when no vault exists at the configured location, which names the target folder and asks for the passphrase twice (at least 12 characters).
- *Open Existing Vault…* on the create-vault screen, to reopen a vault kept in another folder (for example on a new Mac or after preferences were cleared). The location is saved once the vault unlocks.
- An auto-lock warning 30 seconds before locking, with *Stay unlocked* and *Lock now*, and an *Auto-lock* on/off setting.
- Settings (vault location, auto-lock timeout, clipboard TTL) are saved and survive a restart. Settings provided by environment variables are shown as such and never saved. The vault location is saved whenever a vault is unlocked or created.
- Automatic, crash-safe migration of existing vaults to the new format on first unlock.
- The import completion message shows the file's SHA-256.
- The build version (`git describe`) in the window title and logs, embedded by `make build` and CI.
- An MIT `LICENSE` and this changelog.
- Screenshots in the README, and `make screenshots` to re-render them headlessly.
- Installable packages: a macOS app (`vlt.app`, Apple silicon, ad-hoc signed) and a Linux AppImage (x86-64), built by CI after the checks pass and published as a GitHub release for `v*` tags. An app icon, and `make package-mac` and `make package-linux` to build them locally.
- A *Your Data* section in the README: where the vault and settings live, what survives uninstalling and reinstalling, how to back up, restore or move a vault, and what happens if you forget or change the passphrase.

### Changed
- **A redesigned interface.** A teal accent taken from the app icon, with light and dark palettes in which body text, secondary text and text on accent buttons meet WCAG AA contrast. Unlock, create and error screens are centred cards; unlock and create show the app icon. The main view has a header bar with icon buttons and a sidebar whose rows show each secret's type icon, name and group, with a count of the secrets shown. Secrets open with a header (icon, name, type and group) above a labelled form in a card, an action row with Delete on the right, and readable timestamps. Settings are grouped in cards. Long forms now scroll instead of being cut off, and wrapped text on the create screen no longer clips. The window has the app icon.
- **New vault format (format 2).** Each vault has a random X25519 vault key, stored in `vlt.age` encrypted to your passphrase, and secrets are encrypted to the vault key. Unlocking costs one scrypt derivation however many secrets you have, and changing the passphrase rewrites only `vlt.age`, atomically. `vlt.json` records the format.
- Vault work (unlock, save, delete, import, export, passphrase change) runs off the UI thread, with progress shown while scrypt runs.
- Auto-lock measures real inactivity (typing, selections, dialog answers) instead of resetting only on toolbar clicks.
- Locking dismisses open dialogs, empties loaded secrets and blanks forms, and clears the clipboard if it still holds vlt's copy.
- The README and design documents describe memory protection as best-effort and name its limits.
- The TOTP secret in record forms is masked like a password.
- On Linux and the BSDs the default vault follows `XDG_DATA_HOME` (`$XDG_DATA_HOME/vlt/vault`, or `~/.local/share/vlt/vault` when it is unset or relative). A vault already in `~/.local/share/vlt/vault` is still used when the XDG location holds none.

### Removed
These were part of the internal store, crypto and ui APIs (`internal/` packages), not a public interface:
- `Store.Save`, replaced by `Store.Create` (never overwrites) and `Store.Update`.
- `Store.ReEncryptAll`, `Store.IsNew`, `Store.Verify`, `Store.CreateSentinel` and `Store.RecreateSentinel`, superseded by `Create`, `Open`, `Exists` and `ChangePassphrase` in the vault-key design.
- `Store.SetDir`, which was unsynchronised (moving a vault now relocks instead).
- `crypto.NewIdentity` and `Identity.ScryptIdentity`, replaced by `GenerateIdentity`, `ParseIdentity`, `WrapIdentity` and `UnwrapIdentity`.
- `DetailView.SetOnSave` and `FileOps.SetOnSave`, replaced by callbacks wired once when the main view is built.
- Unused code: `Store.Groups` (group suggestions now come from the loaded list), `store.ValidSecretTypes`, `Identity.IsZeroed`, `App.ShowError` and the test-only `UnlockScreen.PassphraseEntry`, and hand-written string helpers replaced by the standard library.

### Fixed
- Opening or switching to the folder above a vault (for example `…/vlt` instead of `…/vlt/vault`) no longer treats the vault as a group of a legacy vault and "migrates" it, which re-encrypted the inner vault's key so its own passphrase stopped working. A subfolder that is itself a vault is now ignored when looking for secrets, and *Open Existing Vault…* points to it instead.
- A vault whose `vlt.age` is missing says so in plain words and suggests restoring it from a backup, even if `vlt.json` is gone too (previously reported as an incorrect passphrase).
- Group names are kept as typed (`Personal Finance`) instead of being replaced by their directory name (`personal-finance`). A new or imported secret whose group differs from an existing group only in case or punctuation uses the existing spelling. Groups saved by earlier versions keep their slugified name, and new secrets in them use that spelling too.
- Every vault write is atomic (temp file, fsync, rename), so a crash or full disk can no longer truncate a secret.
- Changing the passphrase can no longer strand secrets under the old passphrase.
- Creating a secret never overwrites another, including one whose name differs only in case or punctuation.
- A vault folder that holds secrets but lost its `vlt.age` is no longer adopted by any passphrase; a mistyped first passphrase can no longer become the vault's passphrase.
- Moving a vault into a folder that already holds one is refused instead of overwriting its key.
- Editing or deleting a secret selected from the list now updates the list.
- The clipboard is cleared only if it still holds the value vlt copied, each copy gets its full TTL, and the clipboard is cleared on lock and on quit.
- Importing a file fails cleanly on a read error instead of saving a truncated file.
- Passphrase fields are cleared as soon as they are read.

### Security
- 13 vulnerabilities reachable from vlt's code (9 in the Go standard library, 4 in `golang.org/x/image`) are fixed by the patched toolchain `go1.27.3` and `golang.org/x/image` v0.45.0. Unreachable advisories in `golang.org/x/net`, `golang.org/x/crypto`, `golang.org/x/text` and `goldmark` were also cleared by dependency updates.
- CI runs `govulncheck` on every push and pull request, and its GitHub Actions are pinned to commit SHAs with read-only permissions.
