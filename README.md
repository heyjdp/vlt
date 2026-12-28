# vlt

A cross-platform GUI secret manager using [age](https://age-encryption.org/) encryption.

vlt replaces ad-hoc PGP-encrypted text file workflows with a structured, portable vault. Secrets are stored as individual `.age` files in a directory, organised by group, unlocked by a single passphrase. The only key material on disk is the vault key, stored encrypted to your passphrase inside the vault itself. The vault directory is fully portable — copy it anywhere and unlock with the same passphrase.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: light)" srcset="docs/screenshots/light-main.png">
    <img src="docs/screenshots/dark-main.png" alt="vlt: the secret list on the left and a record open on the right" width="720">
  </picture>
</p>

<p align="center">
  <img src="docs/screenshots/dark-unlock.png" alt="The unlock screen" width="360">
</p>

vlt follows the system's light or dark mode. `make screenshots` re-renders the main view and the unlock screen, in dark and light mode, into `docs/screenshots/` with Fyne's software renderer, from made-up sample secrets; no display is needed.

## Features

- **Passphrase-only unlock** — no external key files, no OS keychain dependency
- **Safe vault creation** — when no vault exists at the configured location (first run, or after switching to an empty or missing folder), a dedicated screen shows where the vault will be created and asks for the passphrase twice (at least 12 characters not counting leading or trailing spaces; five or more random words recommended), so a typo can never become the passphrase. The same screen offers *Open Existing Vault…* to pick a folder that already holds a vault, for example after the saved location was lost, and *Use a Vault on a Server…* for one on an SSH server (neither when `VLT_VAULT_DIR` sets the location). A folder without a vault is refused, with a pointer to the subfolder if you picked the folder above a vault, and the new location is saved once the vault unlocks. If the vault directory cannot be read (for example, permission denied) or its server cannot be reached, vlt shows the error and a Retry button rather than offering to create a vault over it
- **age encryption** — each secret is an individual `.age` file encrypted to a random post-quantum vault key (age's hybrid ML-KEM-768 + X25519); the vault key is encrypted to your passphrase with scrypt, so unlocking costs one scrypt derivation however many secrets you have
- **Secure memory (best-effort)** — the vault key's encoded form is held in mlock'd memory via memguard and destroyed on lock; passphrase fields are cleared as soon as they are read, and on lock loaded secrets are emptied and vlt's references to them dropped. Go cannot wipe strings, so the parsed key and secret text live on the heap until garbage-collected
- **Secret types** — passwords, structured login records (URL/username/password/TOTP; the password and TOTP secret are masked), and encrypted files
- **One-time codes** — a record with a TOTP secret shows its current code (usually six digits, as an authenticator app shows), the seconds until it changes, and *Copy Code*, which copies it like any secret (cleared after the clipboard TTL and on lock). Paste the secret a site shows when you set up two-factor authentication: the base32 text (spaces, hyphens and lower case are fine) or the whole `otpauth://totp/…` link from its QR code, whose digits (6–8), period (1–300 s) and algorithm (SHA-1, SHA-256, SHA-512) are honoured. Codes follow RFC 6238; counter-based (HOTP) and Steam Guard codes are not supported, and their links are refused. A new or changed secret that can't be read is refused when you save; one saved earlier shows why it can't make codes, and doesn't stop the record's other fields being saved. **Both factors in one place:** the TOTP secret is kept in the vault with the password, so anyone who unlocks the vault, or guesses its passphrase from a copy, has both. For accounts whose second factor must survive that, keep the TOTP secret in a separate authenticator
- **Groups** — organise secrets into groups (work, personal, etc.) with a dropdown that shows existing groups and accepts new ones
- **Search** — instant filter across secret names, groups, and tags
- **Load problems shown** — if the vault can't be listed (a lost connection, a permission problem), the list says why and offers *Retry*; secret files (or group folders) it can't read (damaged, from another vault, or moved by hand or by a sync tool) are counted under the list, and *Details…* names them. vlt leaves such files untouched
- **Clipboard safety** — copied values are cleared after a configurable TTL (default 30s) with a countdown in the status bar. Each copy gets its own full TTL; the clipboard is cleared only if it still holds the value vlt copied (anything you copied since from another app is left alone); locking the vault or quitting vlt clears it immediately
- **Auto-lock** — vault locks after a configurable period of inactivity (default 5 minutes), zeroing the vault key from memory. Typing, pressing buttons, selecting secrets, moving sliders and answering dialogs count as activity; scrolling and pointer movement do not. With a timeout of a minute or more, a warning appears 30 seconds before locking: *Stay unlocked* (or any other input) restarts the countdown and *Lock now* locks immediately. While the vault is being moved or its passphrase changed, the auto-lock waits for it to finish (up to an hour without input), then counts down in full; *Lock* still locks at once
- **File import/export** — import files via picker (base64-encoded, MIME detected, 10 MiB limit, SHA-256 shown on completion), export to disk via save dialog. Reading, encoding and writing run in the background. A read error fails the import and saves nothing; a failed export write or close is reported and the partial file is removed where possible. Dialogs left open (including file pickers) are dismissed when the vault locks, so an export can never be written after a lock. Saving an import, like saving or deleting a secret, runs one at a time: asked for while another runs, it is refused and the status bar asks you to wait
- **Passphrase verification** — a wrong passphrase fails immediately when `vlt.age` (the wrapped vault key) cannot be decrypted
- **Change passphrase** — atomically rewrites only `vlt.age`; secrets are never re-encrypted, so an interrupted change leaves the old passphrase working
- **Automatic migration** — vaults from earlier versions are upgraded on first unlock, crash-safely: one whose secrets were encrypted directly to the passphrase is migrated, resuming if interrupted, and one from vlt 0.1 to 0.3 gets a post-quantum vault key; an upgrade that stops or fails leaves every secret readable and is made again at a later unlock
- **Move/switch vault** — copy secrets (including the wrapped key) to a new location, or point to a different vault directory. A move cut short (the vault locked, or the connection dropped) can be finished by moving to the same place again, unless the vault changed since; then delete that folder and move again
- **Open another vault from the start screens** — the unlock and create screens have an *Open another vault* box for a folder or a server location, with *Open*; on the unlock and error screens a folder button fills it (on the create screen, *Open Existing Vault…* browses). If the vault can't be read or its server can't be reached, the error screen has the same box, as *Vault location*, filled in with the location that failed, so a server whose address changed can be corrected there. When there are recent vaults, the box has a drop-down of them: the last three vaults opened other than the current one, on this computer or on a server. Choosing one only fills the box; *Open* (or Enter) opens it. A folder must be a full path (`~` is your home folder), and the same folder typed two ways is one location. A location without a vault gets the create screen for it, and a location joins the recent vaults only once a vault there is unlocked or created. None of this is shown while `VLT_VAULT_DIR` sets the location
- **Vaults on a server** — keep the vault in a folder on an SSH server (`me@nas.example:/home/me/vault`), reached with your own ssh setup. Encryption stays on your computer: secrets and the vault key are encrypted before they are sent. See [Vaults on a Server](#vaults-on-a-server)
- **Open-elsewhere warning** — a lock file (`vlt.lock`) records who has the vault open; opening a vault that another copy of vlt has open asks first, because if both save the same secret the last save wins
- **About and bug reports** — *About* in the status bar (on every screen, locked or not) and the *About* menu item (*vlt → About vlt* on macOS, *Help → About* elsewhere) show the version, commit, platform and Go and Fyne versions, with *Copy Details* and *Report a Bug…*, which opens a new GitHub issue with those details filled in. The details never include secrets, paths or names
- **Update check (opt-in)** — *Help → Check for Updates…*, or Settings' *Check Now*, asks GitHub for the latest release and, if it is newer, shows its notes and a link to its page. Settings can also check when vlt starts (off by default) and then, once the vault is unlocked, tells you once about each new release. Nothing is downloaded or installed; see [Updating vlt](#updating-vlt)
- **Cross-platform** — Linux, macOS, Windows, OpenBSD

## Vault Structure

```
vault/
├── vlt.age                  # Vault key, encrypted to the passphrase (scrypt)
├── vlt.json                 # Format marker: {"format":3}, plus "rewrite":true while an upgrade has secrets left to rewrite
├── vlt.lock                 # Who has the vault open (while vlt has it unlocked)
├── vlt.retired.age          # After an upgrade from format 2: the old key, encrypted to the vault key, kept for good
├── vlt.keycopy.age          # After an upgrade from format 2: a copy of the vault key, encrypted to the passphrase, kept for good
├── work/
│   ├── github-api-key.age
│   └── jira-login.age
├── personal/
│   ├── email.age
│   └── bank-login.age
└── default/
    └── misc-token.age
```

- Secrets are stored at `vault/<group>/<slug>.age`
- Groups are plain subdirectories, created on demand. The directory is the slugified group name; the secret keeps the group name as you typed it (`Personal Finance` is shown as typed and stored in `personal-finance/`). Group names that slugify to the same directory are one group, and a new or imported secret typed into `personal finance` joins an existing `Personal Finance` group. A group name with no ASCII letter or digit becomes `default`.
- Filenames are slugified from the secret name (lowercase ASCII letters, digits and `-`). Names that slugify to the same filename, such as `GitHub Key` and `github-key`, cannot coexist in a group: creating one when the other exists is refused, and updating through the other name is refused. Names with no ASCII letter or digit, or whose filename would exceed 255 bytes, are rejected.
- No database, no index file — the directory structure is the index
- `vlt.lock` is written when a copy of vlt unlocks the vault and removed when it locks or quits. A copy that crashes leaves it behind; the next unlock on that computer takes it over. It holds that computer's host name, user name, process ID and when it opened the vault, never a secret. It is not part of the vault: Move and backups don't need it
- On a server, vlt also keeps `.vlt-tmp/`, a private folder for writes in progress. Dot-folders are never groups
- Every write is atomic: vlt writes a `.tmp-*` file beside the target, fsyncs it, renames it into place, and fsyncs the directory (skipped on Windows, where NTFS journals the rename). New group directories are fsynced into their parent too. A crash leaves either the old or the new file, never a partial one. Leftover `.tmp-*` files are ignored and can be deleted.
- Trivially Git-compatible (add `.tmp-*` to the vault's `.gitignore` so an interrupted write never shows up as untracked)

### Default Vault Location

| OS      | Path                                       |
|---------|--------------------------------------------|
| macOS   | `~/Library/Application Support/vlt/vault/` |
| Linux   | `$XDG_DATA_HOME/vlt/vault/` (default `~/.local/share/vlt/vault/`) |
| Windows | `%APPDATA%\vlt\vault\`                     |
| OpenBSD | `$XDG_DATA_HOME/vlt/vault/` (default `~/.local/share/vlt/vault/`) |

On Linux and OpenBSD, a relative `XDG_DATA_HOME` is ignored. A vault created by an earlier vlt in `~/.local/share/vlt/vault/` is still used when `XDG_DATA_HOME` points elsewhere and holds no vault.

Override with the `VLT_VAULT_DIR` environment variable, or move or switch the vault in Settings. If no vault is found at the location, the create screen can open one from another folder or use one on a server; and all three start screens (unlock, create, error) take another location in their box, with a drop-down of the recent vaults. The choice is saved (see [Configuration](#configuration)). Backups, uninstalling and restoring: see [Your Data](#your-data).

## Your Data

By default vlt keeps its data in your user folder, never inside the app, so removing or replacing the app doesn't touch your secrets.

- **Vault** (secrets and the vault key): see [Default Vault Location](#default-vault-location), or wherever you put it with Settings or `VLT_VAULT_DIR`.
- **Settings file**: macOS `~/Library/Preferences/fyne/io.github.heyjdp.vlt/preferences.json`; Linux and OpenBSD `$XDG_CONFIG_HOME/fyne/io.github.heyjdp.vlt/preferences.json` (default `~/.config/fyne/io.github.heyjdp.vlt/preferences.json`); Windows `%APPDATA%\fyne\io.github.heyjdp.vlt\preferences.json`. It holds the vault location, the recent vaults (`recentVaults`: the current one and up to three before it), the auto-lock timeout, the clipboard TTL, whether to check for updates at start-up and the latest release that check announced (`checkUpdates`, `updateNotified`), the last folder used in a file dialog, and a marker (`migratedFrom010`) recording that 0.1.0's settings were checked. No secret, passphrase or key is ever stored there. vlt 0.1.0 kept it under `…/fyne/io.yourorg.vlt/`; later versions carry its vault location, auto-lock timeout and clipboard TTL over on their first start, and leave the old file in place.
- **Exported files** are decrypted copies saved wherever you chose. On macOS, Linux and OpenBSD only you can read them (mode 0600); on Windows, and on drives without Unix permissions (FAT, exFAT, many network shares), the folder's permissions apply. If vlt crashes mid-export, a hidden `.vlt-export-…` file (readable only by you) may be left beside the chosen file; delete it. Exports are not part of the vault; delete them when you no longer need them.

**Network.** vlt connects to nothing on its own. It reaches the network only for a vault on a server (over your ssh) and for the update check: *Check for Updates…* and *Check Now* when you choose them, and at start-up only if you turn that on in Settings. The check is one HTTPS request to `api.github.com` for the latest release's version and notes; it sends nothing about you or your vault beyond what any web request carries (your IP address, and a `User-Agent` of `vlt-update-check`).

**Uninstalling.** Deleting `vlt.app`, the AppImage or the binary leaves the vault and the settings file in place. Uninstaller tools such as AppCleaner often offer to delete `~/Library/Application Support/vlt` as well: that deletes the vault itself, so untick it unless you mean to. For a complete removal, delete the vault folder and the settings folder (`…/fyne/io.github.heyjdp.vlt/`). A vault on a server stays on the server.

**Reinstalling.** A reinstalled vlt finds the vault at the saved location and unlocks with the same passphrase, with every secret, group, tag and file as before. If the settings file was lost and the vault is not at the default location, vlt shows the create screen: choose *Open Existing Vault…* and pick the vault folder (or *Use a Vault on a Server…* and enter its location) instead of creating a new vault. If an older copy is still at the default location (*Move Vault* keeps the original), vlt opens that copy instead; use *Switch Vault (no copy)* in Settings to go back to the right folder.

**Backing up.** Copy the whole vault folder while vlt is locked or closed. The copy must include `vlt.age`: it holds the vault key, and without it no secret can be decrypted, even with the right passphrase. Secret contents are encrypted, so a backup can live on a USB drive or in cloud storage, and its contents are as strong as your passphrase. File and folder names are not encrypted: they show your group and secret names. Leftover `.tmp-*` files can be skipped. For a vault on a server, copy the folder from the server (`scp -r` or `rsync`), or use *Move Vault* in Settings to copy it to a local folder.

**Restoring or moving to a new computer.** Copy the vault folder back to where it was, and vlt finds it. Anywhere else: if vlt shows the create screen, choose *Open Existing Vault…* and pick the folder that contains `vlt.age`; if it shows another vault's unlock screen, type the folder's full path in *Open another vault*, or browse to it with the folder button, and choose *Open*; if another vault is open, use *Switch Vault (no copy)* in Settings.

**Changing the passphrase** rewrites only `vlt.age` (and, in a vault upgraded from format 2, its copy `vlt.keycopy.age`); the vault key stays the same. A backup's `vlt.age` still opens with the old passphrase, and that key decrypts your current secrets too. If you change the passphrase because it may have leaked, destroy backups made before the change.

**Forgetting the passphrase.** There is no recovery: the vault key is encrypted only to your passphrase, and no one can reset it. Keep a copy of it somewhere safe and offline.

## Updating vlt

vlt never updates itself. To update, download the new package from the [releases page](https://github.com/heyjdp/vlt/releases) (*Help → Check for Updates…* says whether there is one and links to it), quit vlt, and replace the old copy: drag the new `vlt.app` over the old one in Applications, or swap the AppImage (the new one has a new file name; `chmod +x` it again). Your vault and settings live outside the app (see [Your Data](#your-data)), so they are kept. On macOS each new download is blocked once, as on first install (see [Packages](#packages)).

- **Vault formats.** `vlt.json` records the vault's format. A newer vlt upgrades an older vault on its first unlock (crash-safe, see [Format versions and migration](#format-versions-and-migration)). An older vlt refuses to open a vault in a newer format ("vault format is newer than this version of vlt supports") and changes nothing, so going back to an older version never damages a vault; it just can't open it. An older copy that already had the vault open when a newer one upgraded it only checks the format when it opens it: it goes on saving with the old key (those secrets stay readable) but can't change the passphrase. Before unlocking a vault with a newer vlt, quit older copies of vlt on every computer that uses it; the newer vlt can put back an upgrade an older copy undid, but quitting them first avoids that (see [Format versions and migration](#format-versions-and-migration)).
- **Checksums.** Each package on the release page has a `.sha256` file. Download both, then, in that folder, run `shasum -a 256 -c vlt-v0.2.0-macos-arm64.zip.sha256` (macOS) or `sha256sum -c vlt-v0.2.0-x86_64.AppImage.sha256` (Linux). Safari may unzip the download and delete the `.zip`; turn off *Open "safe" files after downloading* in Safari's settings, or use another browser, to keep it.
- **Why no self-update.** A secret manager that downloads and runs new code is a target, and vlt's packages are ad-hoc signed rather than signed with a key an updater could check, so the update check only ever shows a link to vlt's own release page.

## Vaults on a Server

A vault can live in a folder on an SSH server instead of on this computer. vlt reads and writes it over SFTP, using the system's `ssh` client, so it uses your `~/.ssh/config` (host aliases, users, ports, `ProxyJump`), your keys, `ssh-agent` and `known_hosts`.

**Locations.** Anywhere vlt takes a vault location (the create screen's *Use a Vault on a Server…*, the location box on the start screens, Settings' Move and Switch, and `VLT_VAULT_DIR`), you can write:

| Form | Example | Notes |
|------|---------|-------|
| `[user@]host:path` | `me@nas.example:/home/me/vault` | Like `scp`. A relative path, or `~/path`, is relative to your home directory on the server |
| `ssh://[user@]host[:port]/path` | `ssh://me@nas.example:2222/srv/vault` | Needed for a port, or a one-letter host name. `ssh://host/~/vault` is under your home directory. As in any URL, write `#`, `?` and `%` in the path as `%23`, `%3F` and `%25` (and a leading or trailing space as `%20`); vlt shows saved `ssh://` locations this way |
| IPv6 | `me@[fd00::1]:/srv/vault`, `ssh://[fd00::1]:22/srv/vault` | The address goes in brackets |

`host` can be a `Host` alias from `~/.ssh/config`. A user or port in the location overrides the config. Host and user names may hold only letters, digits, `.`, `_` and `-` (not first): ssh can substitute them into commands from your ssh config, so anything else is refused. The host must have two or more characters in the short form, so `C:\vault` is always a local path. A local path whose first colon comes before any slash, such as `vault:old`, reads as a server; write `./vault:old`.

**Setting it up.**
1. Connect once from a terminal (`ssh me@nas.example`) so the server's host key is in `known_hosts`. vlt runs ssh in batch mode, which never prompts, so an unknown host key is refused, unless your ssh config sets `StrictHostKeyChecking` to `accept-new` or `no` for that host: vlt passes no host-key options of its own. Hosts reached through `ProxyJump` must be known too.
2. Make sure your key works without a prompt: load it into `ssh-agent`, or use a key without a passphrase. Password logins are not supported. On macOS, `ssh-add --apple-use-keychain ~/.ssh/id_ed25519` stores the key's passphrase in the Keychain; add `UseKeychain yes` and `AddKeysToAgent yes` for the host in `~/.ssh/config` so it is loaded again after a restart.
3. In vlt, enter the location: in *Use a Vault on a Server…* on the create screen, in *Open another vault* on the unlock or create screen, or in *Switch Vault (no copy)* in Settings. If a vault is there, vlt asks for its passphrase; if not, it offers to create one there. To put an existing vault on the server, use *Move Vault* in Settings with the server location.

vlt runs ssh without a terminal, with forwarding, `RemoteCommand` and `LocalCommand` turned off, so the session only carries SFTP. The server needs SFTP with OpenSSH's `posix-rename` and `hardlink` extensions (any OpenSSH `sftp-server`), so writes stay atomic and creating a secret never overwrites another; vlt refuses a server without them. Each file is written in a private folder in the vault, `.vlt-tmp` (mode 0700, so no other user can open a file before its own mode is set), then renamed into place. With OpenSSH's `fsync` extension, which vlt uses when offered, each file is flushed to disk before the rename. SFTP cannot flush a directory, so if the server itself crashes, the most recent change to a file can be lost (the previous version remains), but a file is never left half-written.

**What the server sees.** Secrets and the vault key are encrypted on your computer before they are sent, and your passphrase and decrypted secrets never leave your computer. Two small files are plain text: `vlt.json` (the format number) and `vlt.lock` (who has the vault open: a host name, a user name, a process ID and a time). Like any storage, the server sees the file and folder names (your group and secret names, slugified), file sizes and times. Whoever has the server's files can try passphrases against `vlt.age` offline, as with any copy of the vault, so your passphrase's strength is the protection. Whoever controls the server can also delete files, or put back an older copy of any file, which vlt cannot detect. Use a server you trust to keep your files, and keep backups.

**Connection.** vlt connects when it checks the location and when you unlock, and keeps the connection until the vault locks. If the connection drops, the operation that noticed fails with an error (listing the vault fails as a whole rather than showing some secrets) and the next one reconnects. Nothing is retried automatically, because a write may or may not have landed. A connection that silently dies is noticed after about 45 seconds. A vault on a server needs the server; there is no offline copy. If the server can't be reached when vlt checks the location, vlt shows the error with *Retry* and, unless `VLT_VAULT_DIR` sets the location or the vault already is the default one, *Use the Vault on This Computer* (the default local location). Unless `VLT_VAULT_DIR` sets the location, it also shows the location in a *Vault location* box to correct, with *Open* and a drop-down of the recent vaults. If it fails while unlocking, the error is shown on the unlock screen. Each secret is a file, so listing a large vault over a slow link takes a while; vlt reads up to 8 files at once.

**When the server's address changes.** A server whose address comes from DHCP can get a new one (`10.20.20.101` one day, `10.20.20.109` the next), and vlt then can't reach the vault. Correct the address in the error screen's *Vault location* box and choose *Open*; the new location is remembered once the vault unlocks. The new address must be in `known_hosts` first (connect once from a terminal), because vlt connects only to known hosts. To avoid this, give the server a fixed address (a DHCP reservation on your router), or use a `Host` alias from `~/.ssh/config` in the location (`nas:/home/me/vault`, with `HostName` set to the address), so only the ssh config changes when the address does and vlt's location stays the same. ssh still checks the new address against `known_hosts`, unless the entry also sets `HostKeyAlias` (for example to `nas`), which keeps the server's key under that name whatever its address.

**Two computers, one vault.** Both can use the vault. Creating a secret never overwrites one, but if both edit the same secret the last save wins. `vlt.lock` warns about this: unlocking a vault that another copy of vlt has open shows who has it and since when, and asks before going on. *Open Anyway* takes the lock over; *Cancel* closes the vault again. If the question is not answered within the auto-lock timeout, the vault is closed as if locked. A lock left by a copy of vlt that crashed on this computer is taken over without asking. Computers are told apart by host name, so two computers with the same name count as one. The lock only warns; it never keeps you out.

## Secret Envelope Format

Every `.age` file decrypts to a JSON envelope:

```json
{
  "version": 1,
  "type": "password",
  "name": "GitHub API Key",
  "group": "work",
  "created_at": "2026-03-14T10:00:00Z",
  "modified_at": "2026-03-14T10:00:00Z",
  "tags": ["github", "ci"],
  "notes": "Expires 2027-03-14",
  "value": "ghp_xxxxxxxxxxxx"
}
```

Three secret types share this structure:

- **password** — single-value secrets (API keys, tokens). Uses the `value` field.
- **record** — structured logins. Uses `username`, `password`, `url`, `totp_secret` fields. `totp_secret` holds the base32 secret or the `otpauth://totp/…` link, as entered (trimmed).
- **file** — binary files (SSH keys, certificates). Uses `value` (base64), `original_filename`, `mime_type`, `encoding` fields. 10 MiB size limit.

## Requirements

- **Go 1.26.1+** — [install instructions](https://go.dev/doc/install), or `brew install go` on macOS. `go.mod` also names a patched toolchain (`toolchain go1.27.5`), which the `go` command downloads automatically if yours is older; it fixes standard-library vulnerabilities that `govulncheck` reports
- **A C compiler** — Fyne's desktop driver uses cgo (Xcode command-line tools on macOS, gcc on Linux, MinGW-w64 on Windows)
- **OpenGL/Metal** — required by Fyne for rendering (system libraries, no manual install needed on macOS/Windows; on Linux install `libgl1-mesa-dev xorg-dev libxkbcommon-dev libwayland-dev`; the last is needed from Fyne 2.8, whose GLFW 3.4 also builds a Wayland backend)
- **OpenBSD** — install `mesa-dri` via `pkg_add` for OpenGL support

### Optional Tools

| Tool | Purpose | Install |
|------|---------|---------|
| golangci-lint | Linting and formatting (gofumpt, goimports) | `go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0` |
| govulncheck | Vulnerability scanning | `go install golang.org/x/vuln/cmd/govulncheck@v1.9.0` |
| actionlint | GitHub Actions workflow checks (runs shellcheck on `run:` blocks) | `go install github.com/rhysd/actionlint/cmd/actionlint@v1.7.12` |
| zizmor | GitHub Actions security audit | `pipx install zizmor==1.32.0`, `uv tool install zizmor@1.32.0`, or `brew install zizmor` (unpinned; CI pins 1.32.0) |
| shellcheck | Shell script checks | `brew install shellcheck` or `apt install shellcheck` |
| detect-secrets | Secret scanning (pre-commit hook) | `pipx install detect-secrets` |
| lefthook | Git hooks (`lefthook install`) | `go install github.com/evilmartians/lefthook@latest` |

## Clone and Build

```bash
git clone https://github.com/heyjdp/vlt.git
cd vlt

# Install dependencies
go mod download

# Build (embeds the version from `git describe`, shown in the window title)
make build

# Or with go directly (the version shows as "dev")
go build -trimpath -ldflags="-s -w" -o vlt ./cmd/vlt

# Run
./vlt
```

Or run directly without building a binary:

```bash
go run ./cmd/vlt
```

### Building for Other Platforms

Fyne's desktop driver uses cgo (OpenGL and GLFW), so a plain `GOOS=… go build` cannot cross-compile vlt: it needs a C compiler and system headers for the target, and `CGO_ENABLED=0` does not build at all. Build on each target OS instead (this is what CI does on Linux, macOS and Windows runners):

```bash
go build -trimpath -ldflags="-s -w" -o vlt ./cmd/vlt
```

CI builds the release packages natively on macOS and Ubuntu runners (see [Packages](#packages)). [fyne-cross](https://github.com/fyne-io/fyne-cross) can build several platforms from one machine with Docker, but vlt doesn't use it. OpenBSD builds must be done on OpenBSD.

### Packages

CI builds both packages on every push to `main` and attaches them to the workflow run. Pushing a `v*` tag (for example `v0.1.0`) also publishes them as a GitHub release, with SHA-256 checksums. File names carry `git describe`'s version: the tag on a release (`v0.1.0`), or the tag, commit count and hash in between (`v0.1.0-5-gabc1234`).

| Package | Built on | Runs on |
|---------|----------|---------|
| `vlt-<version>-macos-arm64.zip` (`vlt.app`) | macOS 26 | Apple silicon Macs with macOS 13 or later |
| `vlt-<version>-x86_64.AppImage` | Ubuntu 22.04 | x86-64 Linux with glibc 2.35 or later, OpenGL and an X11 or XWayland session |

**macOS.** The app is ad-hoc signed but not notarised, so macOS blocks its first launch. Move `vlt.app` to Applications and open it. On macOS 15 or later, when it's blocked, go to System Settings → Privacy & Security and click *Open Anyway*. On macOS 13 or 14, Control-click the app and choose *Open*. Or clear the download quarantine: `xattr -dr com.apple.quarantine /Applications/vlt.app`.

**Linux.** `chmod +x` the AppImage and run it; no installation is needed. It needs FUSE (`fusermount` from the `fuse3` or `fuse` package, which desktop distributions include) but not `libfuse2`; without FUSE, for example in a container, run it with `--appimage-extract-and-run`. It uses the system's OpenGL and X11 libraries (`libGL`, `libX11`, `libXrandr`, `libXi`, `libXcursor`, `libXinerama`, `libXxf86vm`), which desktop installations have.

Windows packages are not built yet. To build a package locally, on the OS it targets:

```bash
make package-mac    # vlt.app and dist/vlt-<version>-macos-<arch>.zip, on a Mac
make package-linux  # dist/vlt-<version>-x86_64.AppImage, on Linux (needs curl and sha256sum)
```

`packaging/macos/` holds the `Info.plist` template and `build-app.sh`, which uses only tools that ship with macOS. `packaging/linux/` holds the AppImage's desktop entry, icon and build script, which downloads `appimagetool` and the AppImage runtime at pinned versions and checks their SHA-256. The app ID (`io.github.heyjdp.vlt`) is set in the Makefile and in `cmd/vlt/main.go`; the macOS bundle version is the latest `vX.Y.Z` tag (`0.0.0` before the first release).

## Testing

```bash
# Run all tests
go test ./...

# Run tests as CI does (-race -shuffle=on -timeout 10m)
make test-race

# Run a specific package
go test -race ./internal/crypto/...
go test -race ./internal/store/...
go test -race ./internal/ui/...

# Verbose output
go test -race -v ./...

# With coverage report
go test -race -coverprofile=coverage.out ./...
go tool cover -html=coverage.out
```

The test suite covers:

- **crypto** — vault-key generation, wrap/unwrap with a passphrase, wrong-passphrase rejection, zeroing, encrypt/decrypt round-trips, secrets encrypted to the hybrid post-quantum recipient only, legacy X25519 keys still read (and neither kind of key reading the other's files), a file's recipient kinds read from its header's stanza lines only, legacy passphrase decryption, tampered, truncated or extended files refused (never partly decrypted; damage under the right passphrase is not called a wrong passphrase); a work factor above the cap refused before any key derivation; zeroing the key while a passphrase wrap is deriving returns at once, and that wrap then fails
- **store** — secret types and JSON marshalling, the key set's answers for each state (which key opens a file, whether a save or a passphrase change is allowed, the undone status) without files or scrypt, slugification, name validation, group directories and labels (kept as typed), secret and group IDs (equal exactly when two secrets share a file, or two labels a folder), CRUD operations (create/update/get/delete, and listing with `Contents`), refusal to overwrite on create and on slug collision (the refusal carries the secret already there, or why its file can't be read), vault create/open/exists (a vault in a subfolder is never mistaken for a group), one-scrypt-per-unlock check, passphrase change (only `vlt.age` rewritten; each outcome reported: changed, unchanged for a wrong passphrase, a refused write, a cancelled context or a zeroed key, and maybe changed when a local rename could not be synced; `ChangeOf` counting only an explicit unchanged as unchanged), format-1 migration (straight to a post-quantum key, including resume after a crash, and finishing one that an earlier vlt began), the upgrade of a format-2 vault to a post-quantum key (every secret re-encrypted, two scrypts once, also over SFTP; the old key kept, encrypted to the new one, across a passphrase change and a move, so secrets an older copy saves with it stay readable, and a file on it in a vault without `vlt.retired.age` says so; postponed while another copy of vlt has the vault open or the lock can't be written, and when another copy has claimed it; never replacing an upgrade another copy finished, nor committing if `vlt.age`, its claim, the retired key or the key copy changes just before; not made in the unlock that finished a format-1 migration an earlier vlt began, but at the next; one stopped before its commit made again, a stale claim removed, and one stopped just after it finished; a key that can't be kept, or a key swap that fails, leaves `vlt.age` alone, and a secret that can't be rewritten, or a listing that fails, still unlocks, with the rewrite done next time; a damaged `vlt.retired.age` doesn't stop the unlock; a copy of the new key kept for good in `vlt.keycopy.age`, the new key put back after an older copy wrote the old key into `vlt.age` (with the same passphrase, or, after that copy's passphrase change, reported and recovered with the passphrase from before, which saves nothing until the upgrade is back, never overwrites another X25519 key in `vlt.age` (checked from the headers, so a file no key can read doesn't block it, a file on another key is named in the dialog, and the check is retried when it can't be made), and leaves `vlt.age` alone when `vlt.retired.age` is lost), the key copy left by an abandoned or failed upgrade and finished by the next unlock, removed by one abandoned because another copy changed the passphrase first, and replaced at the next upgrade when it holds no key, and written again when an upgrade is put back; the key copy moved first by a passphrase change (refused if it can't be), which a copy still on the old key refuses, or reports as maybe changed over an upgrade committed meanwhile, and copied by a move; a wrong passphrase still one scrypt; a key swap that may have failed finished by the next unlock; a passphrase change removes a leftover claim, and is refused, unchanged, if another copy replaced `vlt.age` meanwhile; a stale claim removed even while the vault is open elsewhere; a cancelled upgrade fails the unlock and releases the lock; nested vaults, junk files and another vault's X25519 files left alone), atomic writes, vault copy (a vault kept inside the vault's folder is neither copied nor listed as an unreadable secret file; `vlt.age` copied last, so an interrupted copy has none and does not open as a vault; copying again finishes an interrupted copy of the same vault without rewriting what is there, and stops when cancelled while comparing; a copy the vault changed since is refused as such, and a folder without `vlt.age` holding anything else is refused; a `vlt.age` written there meanwhile is never replaced), `Contents` stopping when its context is cancelled, damaged, foreign or misplaced secret files (a flipped byte, another vault's file, a file copied over another secret or into another group, a file that holds no secret) refused by `Get` (not reported as missing), skipped and named by `Contents`; a file given as the vault location refused as not a folder on every system
  - *Storage*: one contract test runs against both the local file system and the SFTP backend (through pkg/sftp's server over an in-process pipe): atomic and exclusive writes, permissions, missing-file errors. A whole vault lifecycle runs on the SFTP backend (create, CRUD, passphrase change, reopen, copy between local and remote, only ciphertext on the server). Other tests cover a passphrase change whose rename reached the server but whose reply was lost (maybe changed, and the new passphrase opens the vault) and one cut off before the rename was sent (unchanged), reconnecting after a dropped connection, refusing a server without safe writes, the ssh arguments, and reporting what a failing `ssh` printed
  - *Locations*: parsing local paths, `host:path` and `ssh://` forms (IPv6, ports, `~`), rejecting values ssh could read as options or that aren't IPv6 addresses, and round trips through `String` (paths with `#`, `?`, `%`, spaces, `@[` or a folder named `~`), also checked by a fuzz test (`go test ./internal/store -run ^$ -fuzz FuzzParseLocation`)
  - *Lock file*: recorded by `Open` and `Create` and removed on close, another computer's lock reported by the opened store and taken over on request (a takeover that cannot write the lock fails and leaves it), a takeover running when the store is closed waited for and its lock released, one after closing refused, a crashed local copy's lock taken over, someone else's lock never removed, nor the next session's when a quick lock and unlock overlap its release; a damaged lock, or one this user may not read, counts as open elsewhere, a dropped connection while reading it is retried, and one that persists, an I/O error or a lock that cannot be written is logged and the vault opens
  - *Server safety*: listings come back sorted by name with names that aren't a single path element dropped, temp files live in a private `.vlt-tmp` (tightened to 0700 if loosened) that is never a group or copied, listing fails as a whole when the connection drops, and a remote close, like a local one, has released the lock when it returns
  - *Real server* (optional): `VLT_TEST_SSH_LOCATION=me@host:/tmp/vlt-test go test ./internal/store -run RealServer` runs the backend against a real OpenSSH server (fsync, modes, 20 secrets, the lock), in a folder that must be empty or absent; it leaves its test vault there, so delete the folder before running it again
- **totp** — the RFC 6238 test vectors for SHA-1, SHA-256 and SHA-512; secrets as sites show them (spaces, non-breaking spaces, hyphens, lower case, padding); `otpauth://` links with their digits, period and algorithm, parameter names in any case, and a `%` or `#` in the label; both ends of each range; every refusal (not base32, empty, unreadable parameters, HOTP, other types, Steam's `encoder`, out-of-range digits or period, unknown algorithm); zero padding; the time left in a period, also before 1970 and after 2262; wiping a key
- **update** — comparing `git describe` versions with release tags (later commits, `-dirty`, pre-releases, development builds), and fetching the latest release from a local test server: the request's headers, rate limits (and other 403s) and other errors, odd or path-like tags refused, the release page built from the tag rather than taken from the answer, redirects only to `api.github.com` over HTTPS, control characters dropped from the notes and long notes shortened, at most 1 MiB read, cancellation
- **ui** — headless [`fyne/test`](https://pkg.go.dev/fyne.io/fyne/v2/test), with inline or queued runners for background work, hand-fired fake timers, and real vaults created with a cheap scrypt work factor. Tests of `App` build it with one rig, `newAppRig` (`apprig_test.go`): options choose the vault (holding given secrets, missing, or a location as written, such as a server), the settings, a queued runner, the version, a failing browser or Fyne's own dialogs, and the rig keeps the test app, window, fake clock, queue, scripted file chooser and the links opened. Its verbs and queries (`unlock`, `lock`, `locked`, `shownScreen`, `busy`, `screenError`, `mainView`, `openSettings`, …) are the one place that knows `App`'s fields, so a test reaches into `App` only for the wiring it checks:
  - *Screens*: create (passphrase confirmation and validation; opening an existing vault in another folder, refusing a folder without one or pointing to the vault below it, ignoring a stale result, and hiding the option under `VLT_VAULT_DIR`; the server-location dialog), unlock (wrong passphrase; naming the vault), and the error screen for an unreadable vault directory or an unreachable server (with a fake `ssh`), including the way back to the local vault; another vault from every start screen: a server that moved corrected in the error screen's box (and not remembered while nothing opens there), Enter opening the box, a recent vault from the drop-down only filling the box (most recent first) and *Open* opening it, no drop-down without recent vaults, the folder button filling the box (on the unlock and error screens only), a typed folder taken as a full, cleaned path with `~` as the home folder, a bad location (empty, relative, no folder on the server) refused with the reason, a missing folder getting the create screen without anything created, the box disabled while unlocking or creating, and nothing offered under `VLT_VAULT_DIR`
  - *Recent vaults*: the last three others, most recent first, also while a new location is shown; a vault opened again, even written another way, moves to the front; a location proposed but never opened is not remembered; none at first; the location saved by an earlier version starts the list; unreadable and repeated entries are skipped; none, and nothing added, under `VLT_VAULT_DIR`
  - *Main view*: built directly over a temporary vault, or over an in-memory one that keeps the store's contract (no `App`, no unlock), with a settable clock, hand-fired timers and scripted file choosers; the panel, one-time code, list and import/export tests below use it. Saves, deletes and imports reach the list, an import re-renders the form it replaced, Settings opens in the detail panel, input in a newly rendered form counts as activity, and one wipe ends the operations (wiping a pending export), stops and blanks the one-time code, blanks the form, empties the loaded secrets and forgets the tracked widgets
  - *One-time codes*: a record shows its code and countdown (rounded up) and ticks to the next code at whole seconds; *Copy Code* copies the digits through the clipboard's countdown; the ticking stops when the panel changes or the vault locks, a stale tick does nothing, and locking blanks the code and wipes the key; an unreadable secret is explained; no code for a record without a secret or before it is saved; an invalid new secret is not saved, while an unchanged old one doesn't block saving other fields; saving or removing a secret updates the code at once, a save that leaves it alone keeps the form, and a save finishing after the user moved on doesn't pull the record back
  - *Updates*: a newer release is offered with its notes and opens its own release page; an up-to-date or development build is told so; failures are reported without internal prefixes; a second request while one runs is ignored and a result after a lock is dropped; answering counts as activity; the start-up check is off by default, silent when up to date, offline or a development build, waits for the unlock, announces each release once (not an older one after a withdrawn release), and says nothing after a manual check; the Settings choice is shown and saved; test apps never reach the network
  - *About*: reachable from the unlock screen and the main view; shows the version, platform and vault state but never the vault's path; *Copy Details* copies it; the menu items are labelled so macOS puts About in the app menu; the issue link carries the details
  - *Opening a vault*: the opener alone, with temporary vaults, a queued runner, hand-fired timers and a real session, without a window: looking at a location and checking a chosen folder, the screen busy until each reports; unlock and create beginning the session; each reason an unlock fails (wrong passphrase, vault gone, leftovers only, key file missing, a damaged format marker, an unreachable server) and a create refused over a vault, in the screen's words; a vault open elsewhere waiting, whether unlocked or created, with the timeout running (none with auto-lock off); *Open Anyway* taking the lock over and beginning the session (and, when the takeover fails, logging it and opening all the same), *Cancel* and the timeout letting the vault go in the background (the timeout before the main goroutine hears of it), a second waiting vault replacing the first, and timers of an answered question doing nothing; abandoning the screen dropping results still to come (stores let go), the waiting vault, a takeover in flight (which quitting then waits for) and a late timeout notice, after which *Open Anyway* does nothing; and a quit racing the timeout still waiting for the vault's release
  - *Lock file*: unlocking takes it, and locking or quitting releases it; a vault open elsewhere asks first in a dialog naming who has it, *Open Anyway* takes over (and does nothing once quitting let the waiting vault go), *Cancel* leaves the other lock alone, and an unanswered question goes away after the auto-lock timeout; locking, the auto-lock, unlocking again and discarding a waiting vault zero the key at once and release the lock in the background, so a release that never finishes blocks neither them nor input, while quitting waits for it a bounded time
  - *Background work*: unlock and create run off the UI thread with progress; stale results after a vault switch or lock are dropped; lock cancels the initial list load
  - *List and detail*: saves, deletes and imports update rows in place (also under a search filter and during the first load); forms save every field, mask secrets, and copy the right value; group suggestions show one spelling per group, a new or imported secret typed into a differently spelled group uses the existing one, and search matches a group by either spelling; a failed load is shown with *Retry*, which reloads; skipped secret files are counted with *Details…* naming them; Retry waits for a load in flight, so a save made meanwhile isn't lost; and no notice shows before the first load or when everything loads
  - *Session*: the session module alone, with real temporary stores, a stand-in for a server store that releases its lock late, and hand-fired timers: begin and end (store closed, context cancelled, earlier work sees the end; beginning again ends the open session), the warning (only with room for it) and auto-lock, the key zeroed before the main goroutine runs and a late timeout notice dropped, activity restarting the countdown and silencing timers already firing, a pause holding off the countdown (input included) until every pause is resumed, then restarting it in full, still locking after an hour without input, ended at once by a lock, and a late or second resume changing nothing, no countdown while locked or with auto-lock off, and quitting closing the open store and those discarded and waiting, within a deadline, for their locks to be released
  - *Auto-lock*: activity resets the countdown, idleness locks, the warning and its buttons work, timeout changes apply, zero disables it
  - *Clipboard*: cleared after the TTL, each copy gets its full TTL, unrelated content is left alone, cleared on lock and quit
  - *Import and export*: driven through *Import File*, *Export File* and a scripted file chooser (Fyne's can't be driven headless); read errors and oversized files save nothing; an import, an import that replaces, a save and a delete never overlap (the second is refused with a request to wait); the decoded file is wiped whichever way an export ends (cancelled, the chooser failing, locked with the dialog open, a failed write, written), and a path chosen after a lock writes nothing; the SHA-256 is reported; failed writes and closes are reported; an exported file has mode 0600 and is a new file renamed into place, so a handle opened on the one the save dialog created never sees the secret, and a symlink planted at the path is replaced rather than written through; in a folder that takes no new files, the existing file is made 0600 and written in place, or not written at all if it can't be made private
  - *Operations*: progress shown while work runs and cleared after, the control that started it disabled meanwhile, a second operation of the same kind refused (with a request to wait) until the first ends, also when it failed, while another kind runs; failures in plain words or handled by the caller; results and failures after a lock dropped; a vault change (move or passphrase change) pausing the auto-lock until it ends, whether it succeeds, fails or outlives the session, and other work not pausing it; one vault change at a time (a switch waits too) while other kinds still start; a vault change that took effect relocking after its own work and then showing its notice, and a failed one not relocking; a switch run at once, then relocking; an outcome that outlives the session reported to `outlived` (success or the error, once) rather than dropped, and nothing said without it; a titled operation's progress dialog; a confirmation runs its action only on Yes, and answering it or typing in it counts as activity; the file and folder choosers use the choice, ignore a cancel, report a failure, close a file chosen after the lock, and a save request is answered exactly once, also when the vault locks with it open
  - *Error wording*: real errors from the store (wrong passphrase, no vault, vault or secret already there, open elsewhere, cancelled or too slow, a bad location, a file that's missing or can't be created) and the update and server errors as those packages wrap them come out as words with the failed action in front, the path and the server's message kept, and no `store.`, `crypto.` or `update.` prefix
  - *Settings*: the settings module on in-memory preferences, without a vault: env → saved → default precedence, clamping on load and in each setter, settings fixed by environment variables neither changed nor saved, a proposed location saved only once committed (the default one too), locations compared by value however written, an unparsable location kept as given, and a round trip of every setting through a restart; in the app, per-setting saves, env-controlled settings disabled; *Browse…* fills in the chosen folder; while the vault is being copied, *Move Vault* is disabled and a second move (also from Settings opened again), a switch or a passphrase change waits; the auto-lock waits for a move or passphrase change and counts down again after it, and locking by hand during a move stops it without a key file at the destination; a passphrase change, driven through the form with a fake store, relocks when changed and otherwise says why under the form; one cut off by a lock says afterwards whether the passphrase changed, worded from the store's outcome (not changed when the lock stopped it; may have been saved when the store can't tell, mentioning the server only for one; otherwise the error); a move to an outdated unfinished copy says to delete it first
  - *Memory hygiene*: passphrase entries cleared on read; lock empties secrets, blanks forms and wipes a pending export
  - *End-to-end flows through the real dialogs*: delete confirmation (Yes and No), import with group selection and replace (Yes and No), an import refused over a differently named secret or a file that can't be read, passphrase change then re-unlock, switch vault, *Browse…* in Settings, export to a file (file choosers scripted)

Crypto, totp and update tests, and most store tests, run in parallel (`t.Parallel()`); the SFTP store tests mostly run serially. Most ui tests run serially, because `fyne/test` replaces the process-global current app. Every test uses `t.TempDir()` for filesystem isolation, and CI runs the whole suite under the race detector, in a random order (`-shuffle=on`), on Linux, macOS and Windows. Tests that need Unix file modes, symlinks, folder permissions that bind the current user, or a shell script standing in for `ssh` skip on Windows (or as root) and say why.

## Linting and Static Analysis

```bash
# Format (gofumpt + goimports, as configured in .golangci.yml)
golangci-lint fmt ./...

# Vet
go vet ./...

# Lint, including a formatting check (requires golangci-lint v2)
golangci-lint run ./...

# Vulnerability scan (requires govulncheck)
govulncheck ./...

# The workflow and shell scripts: actionlint, zizmor, shellcheck
make workflow-lint

# Run everything CI runs (needs the optional tools above, except lefthook and detect-secrets)
make check
```

`make check` only checks; it changes no file (`make fmt` formats). It runs `go vet`, golangci-lint, `go mod tidy -diff` and `go mod verify`, the release-notes script's tests, actionlint, zizmor and shellcheck, the tests under the race detector in a random order (`-shuffle=on -timeout 10m`, as CI), and govulncheck. Without `GH_TOKEN` set, zizmor skips its online audits (impostor commits, known-vulnerable actions); CI runs them.

The lefthook hooks (`lefthook install`) run, before each commit, golangci-lint and its formatting check on the whole module (`./...`) when Go files are staged, and shellcheck, actionlint, zizmor and detect-secrets on the staged files they apply to; before each push, golangci-lint, the race-detector tests and govulncheck. Like `make check`, they never rewrite a file.

Use golangci-lint v2.14 or later: earlier releases cannot read the export data of the Go 1.27 standard library this module's toolchain uses, and fail with "export data version" errors.

The linter set (`.golangci.yml`) is golangci-lint's `standard` set plus `bodyclose`, `dupl`, `errorlint`, `gocritic`, `gosec`, `misspell`, `nilerr`, `nolintlint`, `revive`, `unconvert` and `unparam`. A `//nolint` directive must name its linter and give a reason (`//nolint:gosec // why`), and `nolintlint` reports one that no longer suppresses anything, so remove it. It can't see a directive for a linter that isn't enabled, so name only enabled ones. Two gosec rule groups are excluded for `internal/store`, with the reasons recorded in the config: file paths there are slugified names inside the user's vault directory, and the secret envelope's `password` field exists to be encrypted. golangci-lint checks only the files built for the OS it runs on (Linux in CI), so `internal/store/*_windows.go` are not linted; CI's Windows test job runs `go vet` on them.

### Continuous integration

`.github/workflows/ci.yml` runs on pushes and pull requests to `main`, on `v*` tags, and every Monday (so a newly published vulnerability is reported even when nothing changed; GitHub turns the weekly run off after 60 days without activity in the repository, and *Actions → CI → Enable workflow* turns it back on):
- **lint** — golangci-lint (pinned), which also checks formatting, and the tests of `packaging/release-notes.sh`; on a tag, also checks that `CHANGELOG.md` has a dated section for it
- **workflow-lint** — actionlint (pinned; it also runs shellcheck on every `run:` block), zizmor (pinned, through `zizmorcore/zizmor-action`, which installs it from a hash-pinned wheel; with the read-only job token for its online audits; findings become annotations), and shellcheck on `packaging/`'s scripts
- **test** — on Linux, macOS and Windows: `go vet` and `go test -race -shuffle=on -timeout 10m` (the UI tests are headless; the random order catches a test that relies on another). On Linux only: `go mod tidy -diff` and `go mod verify` (go.mod and go.sum are tidy and match the module proxy), and coverage, whose total is in the job summary and whose profile is a `coverage` artifact
- **vuln** — `govulncheck` (pinned)
- **build** — native builds on Linux, macOS and Windows with cgo enabled, since Fyne cannot be cross-compiled with `CGO_ENABLED=0`
- **package-macos**, **package-linux** — on pushes to `main` and tags, once lint, workflow-lint, test and vuln pass: `vlt.app` (zipped) and the AppImage, uploaded as workflow artifacts. These jobs don't use the Go cache, so a shipped package is always built from scratch
- **release** — on `v*` tags: a GitHub release with both packages and their checksums, and the tag's `CHANGELOG.md` section as its notes (on a tag without a dated section, lint fails, so nothing is packaged or published)

Every action is pinned to a commit SHA, checkout does not persist credentials, and the workflow only has read access to the repository, except the release job, which can write releases. The workflow-lint job keeps it that way: actionlint and zizmor (regular persona) must report no findings.

### Dependency updates

`.github/dependabot.yml` has Dependabot propose updates every Monday as pull requests, which CI checks like any other:
- **Go modules** — minor and patch updates together in one pull request (`build(deps): …`), each major update on its own
- **GitHub Actions** — all together in one pull request (`ci(deps): …`); Dependabot updates each pinned SHA and its version comment

A release must be at least 7 days old before it is proposed (`cooldown`), so a broken or compromised release has usually been caught and withdrawn first. Merge a pull request once CI passes, then cut a release if the update matters to users (a security fix, say); see [Releasing](#releasing).

Security updates, which Dependabot opens as soon as an advisory affects a dependency, need *Dependabot alerts* and *Dependabot security updates* turned on in the repository's settings (*Settings → Advanced Security*); `dependabot.yml` alone doesn't enable them.

Dependabot doesn't cover the tool versions pinned in `ci.yml` (`GOLANGCI_LINT_VERSION`, `GOVULNCHECK_VERSION`, `ACTIONLINT_VERSION`, `ZIZMOR_VERSION`; zizmor-action only knows zizmor versions released before it, so update the two together), the Go toolchain in `go.mod`, or the `appimagetool` and runtime versions and checksums in `packaging/linux/build-appimage.sh`; update those by hand.

### Repository rules

Three rulesets protect the repository (*Settings → Rules → Rulesets*):

- **main: no force-push or delete** — `main` can't be force-pushed or deleted. Nobody can bypass it, so its history can't be rewritten even with the owner's SSH key: changing a ruleset needs a signed-in GitHub session or an admin token.
- **release tags are permanent** — `v*` tags can't be moved or deleted, so a release always points at the code it was built from. Nobody can bypass it either.
- **main: pull requests pass CI** — changes reach `main` through a pull request whose lint, workflow-lint, vuln, test and build jobs pass. Repository admins can bypass it, so the maintainer can still push straight to `main` (GitHub reports the bypass); a red pull request, Dependabot's included, can't be merged.

To force-push or remove a tag deliberately, switch the ruleset off for that one change and back on.

## Releasing

Releases are cut from `main` by pushing a `vX.Y.Z` tag; CI does the rest. Version numbers follow [Semantic Versioning](https://semver.org/). Before 1.0, a minor release (0.2.0) has new features or changes that break vaults or workflows, and a patch release (0.1.1) only fixes and dependency updates; after 1.0, breaking changes need a major release. Only `vX.Y.Z` tags are released: CI fails on any other `v*` tag, so there are no pre-releases.

1. **Start from a green `main`.** Merge the Dependabot pull requests you want, and check that CI passed on the last commit. Pull, so your `main` is the remote's.
2. **Date the changelog.** In `CHANGELOG.md`, rename `## [Unreleased]` to `## [X.Y.Z] - YYYY-MM-DD` (today, UTC) and add an empty `## [Unreleased]` above it. Preview the release notes with `make release-notes TAG=vX.Y.Z`: CI publishes exactly that text, and *Check for Updates…* shows it as plain text (Markdown marks visible), cut to 2000 characters. (`packaging/release-notes.sh` prints the section; `make test-release-notes`, which CI runs, tests it.)
3. **Commit and push**: run `make check` (it runs what CI runs), `git commit -am "chore: release X.Y.Z"`, then `git push origin main`, and wait for CI to pass.
4. **Tag and push the tag**: `git tag -a vX.Y.Z -m "vlt X.Y.Z"`, then `git push origin vX.Y.Z`. CI checks the changelog section; once lint, workflow-lint, test and vuln pass, it builds both packages from scratch (no Go cache) and publishes the release with their `.sha256` files. (The three-OS build job runs too, but doesn't hold the release back.)
5. **Check the release.** On the [releases page](https://github.com/heyjdp/vlt/releases): both packages and both checksum files are there, and the notes match the changelog. Download a package, check it (see [Updating vlt](#updating-vlt)), open it, and confirm that *About* shows the new version. If the changelog's *Changed* entries affect upgrades, install it over the previous version and check them (for the release after 0.1.0: that the vault location, auto-lock timeout and clipboard TTL carry over). A previous version that has *Help → Check for Updates…* (any after 0.1.0) should offer the release; to try it otherwise, run the commit before the tag (`git checkout vX.Y.Z~1 && make run`), which counts as older.

**If something goes wrong.** If a job failed for a reason outside the code (a network error, say), re-run it: a re-run of the release job replaces the release's files and notes. Otherwise, if CI fails before the release is published, fix the problem on `main` and release the next patch version. Release tags can't be deleted or moved (see [Repository rules](#repository-rules)); to reuse the number, switch off the *release tags are permanent* ruleset, delete the tag (`git tag -d vX.Y.Z` and `git push origin :refs/tags/vX.Y.Z`), tag again, and switch the ruleset back on. Once a release is published, people may have it: never move its tag; fix forward with the next patch release.

## Configuration

| Environment Variable     | Default   | Range                     | Description                          |
|--------------------------|-----------|---------------------------|--------------------------------------|
| `VLT_VAULT_DIR`         | (see [Default Vault Location](#default-vault-location)) |                           | Override the vault location: a folder, or a folder on a server (see [Vaults on a Server](#vaults-on-a-server)) |
| `VLT_LOCK_TIMEOUT_MS`   | `300000`  | 30000–1800000, or 0 (off) | Auto-lock after N ms of inactivity   |
| `VLT_CLIPBOARD_TTL_S`   | `30`      | 5–120                     | Clear clipboard after N seconds      |

All settings can also be changed from the Settings screen, including turning auto-lock off. Changes take effect immediately and are saved in Fyne's per-app preferences (see [Your Data](#your-data) for the file's location), so the auto-lock timeout and clipboard TTL survive a restart. The start-up update check (off by default) is set in Settings only; it has no environment variable. The vault location is saved whenever a vault is unlocked or created there, unless `VLT_VAULT_DIR` sets it. A new location (Move or Switch in Settings, *Open Existing Vault…* on the create screen, or a location opened from a start screen's box) therefore sticks only once a vault opens there, so a mistyped path is never remembered. The same goes for the recent vaults that the start screens list: a location joins them only once a vault there is unlocked or created. The default location is remembered too, because on Linux it depends on `XDG_DATA_HOME`, which can differ between a terminal and the desktop's app menu.

Each setting is resolved in this order: environment variable, then the saved value, then the default. A setting provided by an environment variable is shown as such and cannot be changed in Settings, and it is never written to the saved preferences. Out-of-range values are clamped and unparsable ones ignored, with a warning in the log.

## Architecture

```
cmd/vlt/main.go              Entry point, config, Fyne bootstrap
internal/
├── crypto/
│   ├── identity.go          Vault key (post-quantum, or legacy X25519) in memguard; wrap/unwrap with passphrase (scrypt)
│   └── vault.go             Encrypt/decrypt secrets to the vault key; a file's recipient kinds
├── store/
│   ├── secret.go            Secret types, JSON envelope, slugification, group directories and labels
│   ├── store.go             Secret CRUD, list, copy
│   ├── layout.go            Which files are secrets (the directory walker); SecretID and GroupID
│   ├── location.go          Vault locations: local paths, host:path, ssh:// URLs
│   ├── fs.go                Storage interface; the local file system
│   ├── sshfs.go             SFTP storage over the system's ssh client
│   ├── lock.go              vlt.lock: who has the vault open
│   ├── process_*.go         Whether a process is still running (stale locks)
│   ├── console_*.go         Starting ssh without a console window on Windows
│   ├── keyset.go            The vault key, the keys an upgrade keeps, and what they allow
│   ├── vault.go             Create/Open/ChangePassphrase, format marker
│   ├── migrate.go           Crash-safe migration to format 3 (from format 1, and the format-2 key upgrade)
│   └── atomic.go            Atomic file writes
├── totp/
│   └── totp.go              One-time codes (RFC 6238) from a base32 secret or otpauth:// link
├── update/
│   └── update.go            Asks GitHub for the latest release; compares versions
├── ui/
│   ├── app.go               Screen switching (unlock, create, main view), status bar
│   ├── mainview.go          Main view: header bar, list, detail panel and file ops, wired together; wiped on lock
│   ├── opener.go            Opening a vault: location → unlock or create → session, holding the Waiting vault
│   ├── session.go           Vault session: the open store, auto-lock countdown and warning
│   ├── about.go             About dialog: build details, Copy Details, Report a Bug
│   ├── updates.go           Check for Updates: on request, and at start-up if turned on
│   ├── totp.go              A record's one-time code panel (code, countdown, Copy Code)
│   ├── unlock.go            Passphrase entry screen (existing vault)
│   ├── create.go            Create-vault screen (passphrase + confirmation, open existing)
│   ├── runner.go            Runs vault I/O off the UI thread, results via fyne.Do
│   ├── operations.go        Runs what the user asks for: progress, no overlapping changes, confirmations, file choosers
│   ├── picker.go            File and folder choosers (Fyne's dialogs; a scripted fake in tests)
│   ├── errmsg.go            Turns any error into words for people (all error dialogs and labels)
│   ├── activity.go          Tracks user input for the auto-lock countdown
│   ├── clipboard.go         Copies secrets and clears them after the TTL or on lock
│   ├── config.go            Settings module: load (env → saved → default), clamp, env lock, save
│   ├── list.go              Secret browser with search/filter (type icon, name, group)
│   ├── detail.go            View/edit forms for all secret types, clipboard copy
│   ├── fileops.go           File import (picker, base64, MIME) and export
│   ├── secrets.go           The open vault's secrets: create, update, delete, load, one change at a time
│   ├── settings.go          Change passphrase, vault location, lock timeout, clipboard TTL, update check
│   ├── style.go             Shared look: cards, headings, empty states, type icons
│   ├── theme.go             Fyne theme: teal accent, light and dark palettes, text sizes
│   └── icon.png             App icon (256px), embedded for the window, header bar and unlock/create screens
└── testutil/
    └── fixtures.go          Shared test helpers and secret builders
packaging/
├── macos/                   vlt.app bundler (Info.plist template, build-app.sh)
├── linux/                   AppImage: build-appimage.sh, desktop entry, 256px icon
└── release-notes.sh         A release's notes from CHANGELOG.md (tested by release-notes-test.sh)
Icon.png                     App icon (1024×1024), the source of the 256px copies in internal/ui/ and packaging/linux/
```

### Layered Design

```
┌─────────────────────────────────┐
│         Interface Layer         │  cmd/vlt, internal/ui — Fyne GUI
├─────────────────────────────────┤
│         Application Layer       │  internal/store — orchestration, CRUD
├─────────────────────────────────┤
│          Domain Layer           │  internal/store — types, validation
├─────────────────────────────────┤
│       Infrastructure Layer      │  internal/crypto — age, memguard;
│                                 │  internal/totp — one-time codes;
│                                 │  internal/update — release check
└─────────────────────────────────┘
```

- The domain and crypto layers have zero knowledge of the GUI
- The UI layer is thin — it delegates to the store and crypto packages
- `internal/` enforces package boundaries at the compiler level

## Design Decisions

### One scrypt-wrapped vault key

Each vault has a random age identity, the **vault key**. Every secret is encrypted to it, which costs microseconds. The vault key itself is stored in `vlt.age`, encrypted to the passphrase with age's scrypt recipient (work factor N=2^18, random salt). Unlocking therefore runs exactly one scrypt derivation regardless of how many secrets the vault holds, and a wrong passphrase fails immediately on that one file.

An offline attacker with the vault directory still pays one scrypt per passphrase guess, as before, so security depends on passphrase strength. A `vlt.age` asking for more than 2^20 is refused before any derivation, so whoever can write the vault's files can't make unlocking arbitrarily costly. Changing the passphrase rewraps only `vlt.age`, atomically.

The vault key is post-quantum: age's hybrid ML-KEM-768 + X25519 key (`AGE-SECRET-KEY-PQ-1…`), so a secret file copied today is protected against a future quantum computer as long as ML-KEM-768 holds, which one encrypted to a plain X25519 key is not. The hybrid holds as long as either half does. `vlt.age` needs no change for this: age's scrypt recipient is a passphrase, not a public key, and is already post-quantum. See [age's notice](https://age-encryption.org/pq-warning).

The vault stays fully portable: copy the directory anywhere and unlock with the same passphrase. There is no OS keychain dependency, which matters for OpenBSD support. Because `vlt.age` holds the only copy of the vault key, back it up with the rest of the vault, and `vlt.retired.age` too if there is one: it reads secrets still encrypted to the old key. Copy `vlt.keycopy.age` with them too if there is one: it lets vlt put the vault key back if an older copy of vlt writes the old one into `vlt.age`.

### Format versions and migration

`vlt.json` records the on-disk format. Format 1 (before vlt's first release) encrypted every secret directly to the passphrase and used `vlt.age` as a sentinel containing the word "unlocked". Format 2 (vlt 0.1 to 0.3) had an X25519 vault key. Format 3 has a post-quantum one. On unlock, vlt migrates a format-1 vault in place:

1. Generate a vault key and write it, wrapped, to `vlt.migrating.age`.
2. Re-encrypt each secret from the passphrase to the vault key (one atomic write per file; files already migrated are skipped).
3. Atomically replace `vlt.age` with the wrapped key.
4. Write `vlt.json` and delete `vlt.migrating.age`.

A crash at any step leaves a vault that the next unlock finishes migrating, and a migration that fails fails the unlock. Secrets the passphrase can't decrypt are left untouched and reported in a dialog.

A format-2 vault is upgraded the other way round: the new key replaces the old one first, and secrets are re-encrypted after.

1. Claim the upgrade: write the new key, wrapped, to `vlt.migrating.age`, only if no other copy of vlt has.
2. Check that `vlt.age` is still the file this unlock read.
3. Keep a copy of the new key, encrypted to the passphrase, in `vlt.keycopy.age` (if one is already there, the upgrade stops and is abandoned), then the old key in `vlt.retired.age`, encrypted to the new key.
4. Check the claim, `vlt.age`, `vlt.keycopy.age` and `vlt.retired.age` once more, then replace `vlt.age` with the new key. This is the commit: before it the vault is format 2, after it format 3.
5. Write `vlt.json` (`{"format":3,"rewrite":true}`) and delete `vlt.migrating.age`.
6. Re-encrypt each secret still encrypted to the old key, then clear `rewrite`.

No secret is encrypted to the new key before the commit, so an upgrade that stops or fails before it leaves a format-2 vault; the next unlock removes the leftover claim, and the next one that holds the lock upgrades again. After the commit, a secret not yet rewritten is read with the retired key; a rewrite that fails is tried again at a later unlock. Either way the vault opens, every secret stays readable, and *Change Passphrase* and *Move Vault* work in the copy that upgraded. Only cancelling the unlock fails it. The upgrade costs one more scrypt (to wrap the new key), once.

The old key is kept for good, as the retired key. A copy of vlt that already had the vault open (an older version, or one opened with *Open Anyway* while the vault was open elsewhere) still holds the old key and saves secrets with it; vlt reads those with the retired key, and moves each to the new key when it is saved again. Such a copy can't change the passphrase until it unlocks the vault again, which an older version can't do. A passphrase change also refuses, changing nothing, if another copy of vlt replaced `vlt.age` while it was being made; lock the vault, unlock it again and retry. Keeping the retired key adds no exposure: it is encrypted to the new key, and the files it reads are encrypted to the old key whether or not it is kept. A damaged `vlt.retired.age` doesn't stop the unlock; only secrets still on the old key can't be read.

The upgrade, and the rewrite of step 6, run only once vlt holds the vault's lock (`vlt.lock`), so that a rewrite doesn't overwrite a secret another copy is saving; while another copy has the vault open, the upgrade waits for a later unlock. It also waits for the next unlock after finishing a format-1 migration that vlt 0.1 to 0.3 began, since an older copy may be finishing the same migration. vlt 0.3 and earlier refuse a format-3 vault ("vault format is newer than this version of vlt supports"). Nor can they open one while an upgrade's claim is there, from step 1 to step 5, or after an upgrade stopped, until this version unlocks it again; they write nothing. They don't copy `vlt.retired.age` when they move a vault; vlt then says that a secret on the old key needs it, so copy it over from the old place.

An older copy of vlt (0.1 to 0.3) that is already in the middle of writing `vlt.age` when the upgrade commits (finishing a format-1 migration that spans two unlocks of this version, or changing the passphrase without holding the lock, in the few seconds of the commit, or later if it was paused mid-write) can still put its X25519 key back after the commit. So the key copy, `vlt.keycopy.age`, is kept for good: older vlt never writes it, so a key one of them puts back can always be undone. An upgrade abandoned after step 3 leaves its key copy too, including one whose key swap in step 4 failed or may have landed (a reply lost on the way back from a server): the key copy is that upgrade's alone, and the next unlock that holds the lock finishes the upgrade with it. Until then, a copy on the old key can't change the passphrase. The one exception is an upgrade abandoned before it wrote `vlt.age` because another copy changed `vlt.age` to a key other than its own: nothing is encrypted to its key, so it removes its key copy, which would otherwise let the replaced passphrase undo that change, and puts it back if its key then turns up in `vlt.age`. A key copy that holds no key under any passphrase (left empty or cut short when a write on storage without hard links was interrupted) is replaced by the next upgrade, if unchanged; one whose work factor is too high is left alone. An unlock that finds the old key back in `vlt.age`:

- with the same passphrase, reads every secret with both keys and, once it holds the lock, writes the new key back to `vlt.age`. While another copy has the vault open it saves with the old key, which that copy may be using, and *Change Passphrase* is refused until a later unlock has put the new key back. If `vlt.retired.age` is missing, damaged or left by an earlier attempt, it is written again from the key in `vlt.age` first; if it can't be read at all, a later unlock tries again; if it holds an old key other than the one in `vlt.age`, vlt leaves the upgrade alone and says so. This also finishes an upgrade that stopped between steps 3 and 4, or whose replacing of `vlt.age` in step 4 may have failed.
- if the older copy also changed the passphrase, opens with the new passphrase and says that some secrets can't be read with it; *Change Passphrase* is refused, and nothing is upgraded. Unlocking with the passphrase from before that change, which `vlt.age` no longer takes, opens `vlt.keycopy.age`: every secret is readable again. That unlock can't open `vlt.age`, so it saves nothing until, holding the lock, it puts the new key back and the vault goes back to that passphrase; it does so only if the old key the upgrade kept is the key of every secret still on an X25519 key (checked from each file's header; a file no key can read doesn't stop it). Otherwise `vlt.age` may hold some other key, with a secret on it: vlt says the upgrade was undone, names the file, and says to unlock with the passphrase `vlt.age` takes now to copy that secret out, or, if it isn't one of this vault's secrets, to move the file out of the vault folder and unlock again. If the secrets can't be checked (a folder that can't be listed, say), a later unlock tries again. If `vlt.retired.age` is missing or can't be read, `vlt.age` is the only file left holding the old key, so that unlock reads only the secrets on the new key, refuses to save, says the upgrade was undone, and leaves `vlt.age` alone: restore `vlt.retired.age` from a backup.

If an older copy writes `vlt.age` just as an unlock puts the new key back (between its check of `vlt.age` and its write), that write is overwritten: no secret is lost, since the retired key reads what that copy saved, but a passphrase it set is replaced.

A passphrase change moves `vlt.keycopy.age` to the new passphrase too, before replacing `vlt.age`, and puts it back if `vlt.age` can't be replaced; if it can't move the file, it refuses, changing nothing. A change cut short between the two files is finished by the next unlock with the new passphrase. A copy that hasn't upgraded (still on the old key) refuses to change the passphrase while a key copy exists, and if it finds one, or can't tell, just after changing the passphrase (another copy upgrading at that moment), says the change may or may not have been made: unlock the vault with the current passphrase (locking it first if it is open) and change it again, or, if the current passphrase is refused, use the new one. *Move Vault* copies the key copy just before `vlt.age`, and one that can't be read doesn't stop the unlock. Since the key copy is normally the same file as `vlt.age`, a wrong passphrase still costs one scrypt; an unlock that finds the old key back, or recovers with the passphrase from before, costs two. Vaults created new, and format-1 vaults migrated, have no key copy. Quitting older copies of vlt, on every computer that uses the vault, before unlocking it with this version is still good practice: it avoids all of this.

### Group-based directory structure

Secrets are stored at `vault/<group>/<slug>.age` rather than by type. Groups are user-defined (e.g. "work", "personal") and created as subdirectories on demand. This keeps the vault browsable in a file manager and makes it natural to organise secrets the way users think about them. The type (password/record/file) is stored in the JSON envelope, not in the path.

### JSON envelope inside age

Each `.age` file decrypts to a JSON document rather than raw secret data. This allows storing metadata (name, type, group, tags, timestamps, notes) alongside the secret value in a single encrypted file, with no unencrypted index or manifest.

### Fyne for the GUI

Fyne produces a single binary with no runtime dependencies beyond the system's OpenGL libraries (it links them dynamically through cgo). It supports Linux, macOS, Windows, and OpenBSD. The alternative (Qt via PySide6) has incomplete OpenBSD support and requires a bundled runtime for distribution.

### memguard for secure memory

The vault key's encoded form is stored in a memguard LockedBuffer, which provides mlock (prevents swapping to disk), guard pages (detect buffer overflows), and explicit zeroing. The buffer is destroyed on lock and on exit.

This is best-effort, and the limits are worth stating plainly. Go strings cannot be wiped, so age's parsed identity, the passphrase as typed, and every decrypted secret shown in the UI live on the ordinary Go heap until the garbage collector reclaims them. vlt narrows the exposure instead:
- passphrase fields are cleared as soon as they are read
- on lock, loaded secrets are emptied and the form's fields blanked (Fyne may keep old widgets cached for a while), vlt's references to them are dropped, open dialogs are dismissed, and the clipboard is cleared if it still holds vlt's copy
- decrypted byte buffers that vlt owns are zeroed after use (copies made inside libraries are not)

It does not, and in Go cannot, guarantee that secret text is erased from memory.

## Reporting Bugs

Open *About* (bottom right of the window; or *vlt → About vlt* on macOS, *Help → About* elsewhere) and choose *Report a Bug…*: it opens a new issue at [github.com/heyjdp/vlt](https://github.com/heyjdp/vlt/issues) with the build details already filled in (version, commit, platform, Go and Fyne versions, and whether the vault is local or on a server, locked or unlocked). (*Help → Report a Bug…* goes straight there.) Or choose *Copy Details* and paste them into your report. Please never paste secrets, passphrases or vault files into an issue.

## Changelog

See [CHANGELOG.md](CHANGELOG.md).

## License

BSD 3-Clause — see [LICENSE](LICENSE). vlt is provided as is, without warranty of any kind; the copyright holder and contributors are not liable for any damages arising from its use, including lost or exposed secrets. Versions up to 0.1.0 were released under the MIT License.
