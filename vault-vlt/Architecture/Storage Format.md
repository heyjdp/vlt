---
title: Storage Format
tags:
  - architecture
  - store
created: 2026-10-27
---

# Storage Format

## Directory layout

```mermaid
graph TD
    root["vault/"] --> key["vlt.age<br/><i>Enc_scrypt(AGE-SECRET-KEY-PQ-1…)</i>"]
    root --> fmt["vlt.json<br/><i>{&quot;format&quot;:3}</i>"]
    root --> lock["vlt.lock<br/><i>who has it open</i>"]
    root --> ret["vlt.retired.age<br/><i>Enc_vaultkey(AGE-SECRET-KEY-1…)</i><br/><i>after an upgrade from format 2</i>"]
    root --> kc["vlt.keycopy.age<br/><i>Enc_scrypt(AGE-SECRET-KEY-PQ-1…)</i><br/><i>after an upgrade from format 2, kept for good</i>"]
    root --> g1["default/"]
    root --> g2["work/"]
    g1 --> f1["github-key.age"]
    g2 --> f2["aws-prod.age"]
    g2 --> f3["id-rsa.age"]
```

- Default location: `~/Library/Application Support/vlt/vault` (macOS), `%APPDATA%\vlt\vault` (Windows), and `$XDG_DATA_HOME/vlt/vault` on other systems, or `~/.local/share/vlt/vault` when `XDG_DATA_HOME` is unset or relative. A vault already in `~/.local/share/vlt/vault` is kept when the XDG location holds none. You can override it with `VLT_VAULT_DIR`.
- Or on an SSH server: `[user@]host:path` or `ssh://[user@]host[:port]/path`, the same layout read and written over SFTP ([[ADR-002 Vaults on a server over the system ssh]]).
- Permissions: directories `0700`, files `0600` (on a server too: set explicitly, since SFTP applies the server's umask).
- `vlt.lock` is JSON `{host, user, pid, since, token}`, written when a copy of vlt opens or creates the vault (`store.Open`, `store.Create`) and removed when it locks or quits; a crashed copy leaves it, and the next unlock on that computer takes it over ([[F26 Vault lock file]]). It is not part of the vault: `CopyTo` skips it.
- On a server, `.vlt-tmp/` (0700) holds writes in progress. Directory walks skip dot-folders, which can never be groups (group directories are slugs).
- Path: `vault/<NormalizeGroup(group)>/<Slugify(name)>.age`. `store.SecretID` (from `Secret.ID()`) is this rule as a comparable value, and `store.GroupID` (from `GroupIDOf(label)`) the group-folder part; the UI compares them rather than slugifying names itself ([[F39 Secret files and keys]]).
- The envelope's `group` is the name as typed and trimmed (`GroupLabel`); only the directory is slugified. Labels that differ only in case or punctuation (`Personal Finance`, `personal-finance`) share one directory. The UI lists one label per directory and files new secrets under the existing spelling.
- A subdirectory holding `vlt.json`, `vlt.migrating.age`, `vlt.retired.age` or `vlt.keycopy.age` is a nested vault, not a group: `Contents`, `CopyTo`, `Exists`, `Open` and migration ignore its files (one walker, `groupFolders`, since [[F39 Secret files and keys]]). Other nested vaults can't be told apart by layout (a secret named "vlt" is stored in its group as `vlt.age`), so `Open` accepts a passphrase only if a probed file decrypts to a secret's JSON envelope, and migration never re-encrypts a file that decrypts to anything else (another vault's sentinel or key).
- Secrets are encrypted to the vault key, a post-quantum key (age's hybrid ML-KEM-768 + X25519; one `mlkem768x25519` stanza per file). `vlt.age` holds that key, encrypted to the passphrase (scrypt). `vlt.json` records the format version: 3, or 2 for a vault from vlt 0.1 to 0.3, whose key is X25519 (`AGE-SECRET-KEY-1…`, `X25519` stanzas) until an unlock upgrades it ([[ADR-003 Post-quantum vault key]]). After an upgrade it also has `"rewrite": true` until every secret has been re-encrypted to the new key; older vlt ignores the field. `vlt.migrating.age` exists only while a vault is being migrated from format 1, or claimed by an upgrade from format 2; `Open` reads it only to resume a format-1 migration, and a leftover claim is removed by the next unlock or passphrase change. An upgraded vault also has `vlt.retired.age`: its old X25519 key, encrypted to the post-quantum key, kept for good so that files still encrypted to it (saved by an older copy of vlt, or not yet rewritten) stay readable. `CopyTo` copies it; vlt 0.3 and earlier don't. An upgrade that stops after keeping the old key may leave one in a format-2 vault; it is not read, and the next upgrade replaces it.
- An upgraded vault also has `vlt.keycopy.age`, the key copy: the vault key again, wrapped to the passphrase exactly as `vlt.age` holds it, kept for good. Older vlt never writes it, so when an older copy of vlt puts the X25519 key back in `vlt.age` (it was writing `vlt.age` when the upgrade committed, or was paused mid-write), an unlock can put the new key back, or recover it with the passphrase from before that copy's change. Since the two files are normally the same, a wrong passphrase is tried on the key copy only when they differ. A passphrase change in a copy holding the post-quantum key replaces the key copy just before `vlt.age` (and puts it back if that fails; one it can't replace refuses the change), so a change cut short leaves the new passphrase opening it, and the next unlock with that passphrase finishes the change; a copy on the X25519 key refuses to change the passphrase while a key copy exists. `CopyTo` copies it just before `vlt.age`, a folder holding only it is still a vault, and one that can't be read is logged. A key copy that holds no key under any passphrase (empty, or cut short) is replaced by the next upgrade. New vaults and format-1 migrations have none ([[ADR-003 Post-quantum vault key]]).

## Slug function

$$
\operatorname{slug}(s) = \operatorname{trim}_{\texttt{-}}\Big(\operatorname{replace}_{[^{a\text{-}z0\text{-}9}]^{+}\,\to\,\texttt{-}}\big(\operatorname{lower}(\operatorname{trim}(s))\big)\Big)
$$

`slug` is **not injective**. Many names map to the same file:

| Name | Slug |
|---|---|
| `GitHub Key` | `github-key` |
| `github-key` | `github-key` |
| `GitHub_Key!` | `github-key` |
| `日本` / `!!!` | *(empty)*: rejected by `NewSecretName` |

Because `slug` isn't injective, `Create` writes exclusively (temp file + `link`) and returns `ErrSecretExists` if the file exists. `Update` requires the stored name to match exactly. Slugs longer than 251 bytes are rejected, so `<slug>.age` fits in a 255-byte filename. See [[F03 Prevent silent overwrites]].

> [!tip] Safety property
> Because the path uses only the slugs of group and name, which only emits `[a-z0-9-]`, path traversal (`../`) is impossible. Keep that property in whatever replaces it.

## Secret envelope

Each `.age` file decrypts to an indented JSON document (`internal/store/secret.go`):

```jsonc
{
  "version": 1,
  "type": "password | record | file",
  "name": "GitHub Key",
  "group": "work",
  "created_at": "2026-10-27T09:00:00Z",
  "modified_at": "2026-10-27T09:00:00Z",
  "tags": ["dev"],
  "notes": "",
  "value": "...",            // password type; base64 body for file type
  "username": "", "password": "", "url": "", "totp_secret": "",
  "original_filename": "", "mime_type": "", "encoding": "base64"
}
```

`totp_secret` holds the base32 secret or the `otpauth://totp/…` link, trimmed, as entered; vlt makes RFC 6238 codes from it ([[F32 TOTP codes]]).

File secrets are base64-encoded inside `value`, so a 10 MiB import becomes about $\tfrac{4}{3}\times 10 \approx 13.3$ MiB of JSON. `Contents()` decrypts **every** file, including large file secrets, just to show names. An unencrypted-name index or a separate encrypted metadata file would avoid that.

## Write semantics

Every write goes through the storage interface `vaultFS` ([[F24 Storage abstraction]]). Locally that is `writeFileAtomic` (`internal/store/atomic.go`), added by [[F02 Atomic file writes]]:

```mermaid
flowchart LR
    T["CreateTemp<br/>.tmp-* in same dir"] --> W[write] --> C["chmod 0600"] --> S[fsync file] --> R["rename over target"] --> D["fsync dir<br/>(not on Windows)"]
```

- A crash leaves either the old file or the new one, never a truncated file.
- New group directories are fsynced into their parent (`mkdirAllSynced`).
- Leftover `.tmp-*` files never end in `.age`, so `Contents` and `CopyTo` skip them.
- On a server ([[F25 SFTP backend and server locations]]), a write goes through these steps:
  1. Create a `.tmp-*` file exclusively in the private `.vlt-tmp/` folder, so no other user can open it before step 2.
  2. `chmod 0600`, before any data is written.
  3. Write it.
  4. `fsync`, when the server offers `fsync@openssh.com`.
  5. `posix-rename@openssh.com` over the target.

  Exclusive creates use `hardlink@openssh.com` instead of the rename (or an `O_EXCL` create where the file system cannot link). SFTP cannot fsync a directory, so a server crash can undo the last rename, leaving the previous version, never a partial file.
- Atomicity is **per file**. Since [[F01 Scrypt-wrapped identity]], passphrase change rewrites only `vlt.age` (and the key copy, below). A format-1 migration stages the new key in `vlt.migrating.age` (created exclusively), re-encrypts secrets one atomic write at a time, swaps `vlt.age` only after every secret is done, then writes `vlt.json`. The format-2 upgrade is the other way round: it claims the vault with `vlt.migrating.age` (created exclusively), keeps a copy of the new key in `vlt.keycopy.age` (created exclusively) and then the old key in `vlt.retired.age`, and replaces `vlt.age`, its one commit, before any secret is re-encrypted; then it writes `vlt.json` with `rewrite`, removes the claim, and re-encrypts secrets one atomic write at a time. No secret is encrypted to the new key before the commit, so a stop at any point leaves every secret readable; an upgrade abandoned after writing `vlt.keycopy.age` (including one whose swap of `vlt.age` failed or may have landed) leaves it, and the next unlock that holds the lock finishes the upgrade with it, unless another copy changed `vlt.age` to another key before the upgrade wrote it, in which case the key copy is removed (and put back if its key then turns up in `vlt.age`). A passphrase change after an upgrade writes two files, `vlt.keycopy.age` first, then `vlt.age`.

## Related
- [[Architecture Overview]]
- [[Unlock Flow]]
