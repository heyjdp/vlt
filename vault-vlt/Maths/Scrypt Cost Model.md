---
title: Scrypt Cost Model
tags:
  - maths
  - crypto
  - performance
created: 2026-10-27
---

# Scrypt Cost Model

Why encrypting every secret to an age **scrypt recipient** made vlt slower with every secret added, and what the [[ADR-001 Scrypt-wrapped X25519 identity|vault-key design]] changed. Format 2 shipped in [[F01 Scrypt-wrapped identity]].

## Scrypt memory per derivation

scrypt's memory use is

$$
M = 128 \cdot r \cdot N \ \text{bytes}
$$

age uses $r = 8$ and a default work factor $\log_2 N = 18$:

$$
M = 128 \cdot 8 \cdot 2^{18} = 2^{7} \cdot 2^{3} \cdot 2^{18} = 2^{28}\ \text{B} = 256\ \text{MiB}
$$

Each `crypto.Decrypt` call allocates and fills about 256 MiB. Running $k$ of them in parallel would need $256k$ MiB, so they can't be usefully parallelised on a desktop.

## Time model

Let

- $n$ = number of secrets in the vault
- $t_s$ = time for one scrypt derivation ($\approx 0.5$–$1\,\text{s}$ on an Apple M-series; the store tests take 1–3 s each)
- $t_x$ = time to unwrap the file key (X25519, or ML-KEM-768 + X25519 since [[F54 Post-quantum vault key]]) plus ChaCha20-Poly1305 of a small payload ($\sim 10^{-4}\,\text{s}$)

### Format 1, before F01 (one scrypt per file)

| Operation | Cost |
|---|---|
| Unlock (verify sentinel + list) | $T_\text{unlock} = (n+1)\,t_s$ |
| Save one secret (encrypt + list refresh) | $T_\text{save} = t_s + n\,t_s = (n+1)\,t_s$ |
| Change passphrase (list + re-encrypt all) | $T_\text{rekey} = 2n\,t_s$ |

In format 1 the save cost landed **on the UI goroutine**, because `onSave` → `SecretList.Refresh` ran synchronously. This was fixed in [[F10 Keep vault IO off the UI goroutine]]: saves run in the background and update one row without re-listing.

### Formats 2 and 3 (scrypt wraps one vault key)

| Operation | Cost |
|---|---|
| Unlock | $T'_\text{unlock} = t_s + n\,t_x$ |
| Save one secret | $T'_\text{save} \approx t_x$ (encrypt only; one list row updated) |
| Change passphrase | $T'_\text{rekey} = 2\,t_s$ (rewrap one file; in an upgraded vault the same wrapped key also replaces the key copy, `vlt.keycopy.age`, at no extra scrypt) |
| Upgrade from format 2 (once) | $2\,t_s + 2n\,t_x$ (unwrap, wrap the new key; re-encrypt each secret) |
| Unlock of an upgraded vault (with `vlt.keycopy.age`) | $t_s + n\,t_x$, and $t_s$ for a wrong passphrase, as long as the key copy is the same file as `vlt.age`; $2\,t_s + n\,t_x$ when an older copy put the old key back, or to recover with the passphrase from before its change (plus re-encrypting what was saved with the old key meanwhile), and $2\,t_s$ for a wrong passphrase while the two files differ |

### Speed-up

$$
S(n) = \frac{T_\text{unlock}}{T'_\text{unlock}} = \frac{(n+1)\,t_s}{t_s + n\,t_x}
\;\xrightarrow{\;t_x \ll t_s\;}\; n+1 \quad\text{for } n \ll t_s/t_x \approx 10^{4}
$$

## Worked numbers ($t_s = 0.75\,\text{s}$, $t_x = 0.1\,\text{ms}$)

| $n$ | Unlock, format 1 | Unlock, format 2 or 3 | Save, format 1 (UI frozen before F10) |
|---:|---:|---:|---:|
| 10 | 8.3 s | 0.75 s | 8.3 s |
| 50 | 38 s | 0.76 s | 38 s |
| 200 | 2.5 min | 0.77 s | 2.5 min |

```mermaid
%%{init: {"themeVariables": {"xyChart": {"backgroundColor": "transparent", "plotColorPalette": "#e5484d, #30a46c"}}}}%%
xychart-beta
    title "Unlock time vs number of secrets (t_s = 0.75 s)"
    x-axis "secrets (n)" [10, 25, 50, 100, 150, 200]
    y-axis "seconds" 0 --> 160
    line [8.25, 19.5, 38.25, 75.75, 113.25, 150.75]
    line [0.75, 0.75, 0.76, 0.76, 0.77, 0.77]
```

<span style="color:#e5484d">■</span> format 1 (before F01) $(n+1)\,t_s$ · <span style="color:#30a46c">■</span> format 2 or 3 $t_s + n\,t_x$

> [!note] Security isn't weakened
> An attacker with the vault directory still has to break one scrypt derivation (on `vlt.age`) per passphrase guess, which is exactly the cost they face today. The per-file scrypt adds no security, because every file uses the same passphrase. See [[Passphrase Strength]].

## Related
- [[F01 Scrypt-wrapped identity]]
- [[F10 Keep vault IO off the UI goroutine]]
- [[Unlock Flow]]
