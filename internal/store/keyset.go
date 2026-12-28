package store

import "github.com/heyjdp/vlt/internal/crypto"

// keySet is the vault key a Store holds, with the keys a format upgrade
// keeps beside it (the retired key, and the key copy's key while vlt.age
// holds an X25519 key again), and whether an older copy of vlt undid the
// upgrade for this Store (see migrate.go). Open sets it up and moves it
// between states; once the Store is returned it no longer changes, so it
// needs no lock: only its keys' Zero runs later, which crypto.Identity
// makes safe to call at any time.
type keySet struct {
	// vault is the key this Store encrypts to: the key vlt.age holds or,
	// while oldKeyUnverified is set, is assumed to hold.
	vault *crypto.Identity
	// retired, if set, is the vault's previous, X25519 key, which a format
	// upgrade replaced and keeps (see migrate.go): it reads files still
	// encrypted to it. Nothing is encrypted to it.
	retired *crypto.Identity
	// pqKey, if set, is an upgrade's post-quantum key, read from
	// vlt.keycopy.age, while vlt.age holds an X25519 key: it
	// reads files encrypted to it, and nothing is encrypted to it until
	// restoreKey is written back to vlt.age.
	pqKey *crypto.Identity
	// restoreKey is vlt.keycopy.age, which upgradeKey writes back to
	// vlt.age once it holds the lock, when an older copy of vlt put the old
	// key back after the upgrade's commit.
	restoreKey []byte
	// oldKeyUnverified records that the X25519 key this Store holds as
	// vault is the retired one, assumed to be the one in vlt.age, which this
	// Store couldn't open (openKeyCopy): it saves nothing until the upgrade
	// is put back.
	oldKeyUnverified bool
	// rekeepRetired records that vlt.retired.age is missing, damaged or
	// left by an earlier attempt, and restoreUpgrade writes it again from
	// the key in vlt.age.
	rekeepRetired bool
	// undone records that vlt.age holds an X25519 key again after an
	// upgrade, and this Store can't put the upgrade's key back (ErrUpgradeUndone).
	// Only markUndone sets it, together with undoneWhy and undoneBy, and
	// nothing clears it; undoneStatus ignores those two without it.
	undone bool
	// undoneWhy says why the upgrade is undone, while undone is set.
	undoneWhy UndoneReason
	// undoneBy is the secret file that stopped an upgrade being put back
	// (see UpgradeReport.BlockedBy).
	undoneBy string
}

// open decrypts a vault file: a file encrypted to an X25519 key in a
// post-quantum vault with the retired key (errNoRetiredKey if there is
// none); a post-quantum file in a vault whose key an older copy put back
// with the key copy's key (ErrUpgradeUndone if there is none); and any
// other file with the vault key.
func (k *keySet) open(ciphertext []byte) ([]byte, error) {
	to := crypto.RecipientsOf(ciphertext)
	switch {
	case to.X25519 && k.vault.PostQuantum():
		switch {
		case k.retired != nil:
		case k.undone:
			return nil, ErrUpgradeUndone
		default:
			return nil, errNoRetiredKey
		}
		return crypto.Decrypt(k.retired, ciphertext)
	case k.pqKey != nil && to.PostQuantum:
		return crypto.Decrypt(k.pqKey, ciphertext)
	case k.undone && !k.vault.PostQuantum() && to.PostQuantum:
		return nil, ErrUpgradeUndone
	}
	return crypto.Decrypt(k.vault, ciphertext)
}

// maySave returns nil if a secret may be saved with the vault key, and
// otherwise why not: errRestorePending while the vault key is the retired
// one, only assumed to be vlt.age's (oldKeyUnverified) and the upgrade is
// still to be put back; ErrUpgradeUndone when the upgrade is undone and the
// vault key is post-quantum, since vlt.age then holds an X25519 key this
// Store doesn't have, and copies holding it couldn't read what this one
// saved.
func (k *keySet) maySave() error {
	if k.restoreKey != nil && k.oldKeyUnverified {
		return errRestorePending
	}
	if k.undone && k.vault.PostQuantum() {
		return ErrUpgradeUndone
	}
	return nil
}

// encrypt encrypts plaintext to the vault key. It doesn't ask maySave:
// a save asks first, and a format-1 migration or an upgrade's rewrite runs
// only in states maySave allows.
func (k *keySet) encrypt(plaintext []byte) ([]byte, error) {
	return crypto.Encrypt(k.vault, plaintext)
}

// mayChangePassphrase returns nil if the passphrase may be changed, and
// otherwise why not: ErrUpgradeUndone while the upgrade is undone, since a
// new passphrase would lose the way back, and errRestorePending while the
// upgrade's key is still to be written back to vlt.age.
func (k *keySet) mayChangePassphrase() error {
	switch {
	case k.undone:
		return ErrUpgradeUndone
	case k.restoreKey != nil:
		return errRestorePending
	}
	return nil
}

// undoneStatus returns why the upgrade is undone for this Store and the
// secret file that blocks putting it back (see UpgradeReport), or
// NotUndone and "" if it isn't undone.
func (k *keySet) undoneStatus() (UndoneReason, string) {
	if !k.undone {
		return NotUndone, ""
	}
	if k.undoneWhy == NotUndone {
		// Undone without a recorded reason: report it, with the
		// advice for the most likely one, rather than hide it.
		return UndoneOtherPassphrase, k.undoneBy
	}
	return k.undoneWhy, k.undoneBy
}

// zero zeroes every key the set holds.
func (k *keySet) zero() {
	k.vault.Zero()
	for _, key := range []*crypto.Identity{k.retired, k.pqKey} {
		if key != nil {
			key.Zero()
		}
	}
}

// postQuantum reports whether the vault key is post-quantum: false for a
// format-2 vault's X25519 key, which upgradeKey replaces, and while vlt.age
// holds an X25519 key again after an upgrade.
func (k *keySet) postQuantum() bool {
	return k.vault.PostQuantum()
}

// hasRetired reports whether the set holds a retired key.
func (k *keySet) hasRetired() bool {
	return k.retired != nil
}

// holdsKeyCopy reports whether the set holds the key copy's post-quantum
// key beside an X25519 vault key.
func (k *keySet) holdsKeyCopy() bool {
	return k.pqKey != nil
}

// restorePending reports whether the key copy is still to be written back
// to vlt.age (restoreUpgrade).
func (k *keySet) restorePending() bool {
	return k.restoreKey != nil
}

// The transitions below are made only while Open sets the Store up, before
// it is returned.

// holdRetired keeps old, the retired key read from vlt.retired.age, beside
// a post-quantum vault key; nil means there is none.
func (k *keySet) holdRetired(old *crypto.Identity) {
	k.retired = old
}

// upgradeTo makes next, a post-quantum key just committed to vlt.age, the
// vault key, and the X25519 key it replaced the retired key (commitNewKey).
func (k *keySet) upgradeTo(next *crypto.Identity) {
	k.vault, k.retired = next, k.vault
}

// holdKeyCopy holds next, the key copy's post-quantum key, beside the
// X25519 vault key in vlt.age (Store.holdKeyCopy): it reads files
// encrypted to it, and nothing is encrypted to it.
func (k *keySet) holdKeyCopy(next *crypto.Identity) {
	k.pqKey = next
}

// planRestore records that wrapped, vlt.keycopy.age, is to be written back
// to vlt.age (restoreUpgrade), with vlt.retired.age written again first
// from the vault key if rekeepRetired.
func (k *keySet) planRestore(wrapped []byte, rekeepRetired bool) {
	k.restoreKey, k.rekeepRetired = wrapped, rekeepRetired
}

// assumeOldKey sets up a set opened through the key copy (openKeyCopy):
// its post-quantum vault key is held as the key copy's key instead, and
// old, the retired key, becomes the vault key, assumed to be the X25519 key
// in vlt.age, which the passphrase didn't open. keyCopy is to be written
// back to vlt.age, and nothing is saved until it is (maySave).
func (k *keySet) assumeOldKey(old *crypto.Identity, keyCopy []byte) {
	k.vault, k.pqKey, k.restoreKey, k.oldKeyUnverified = old, k.vault, keyCopy, true
}

// markUndone records that the upgrade is undone for this Store, why, and
// the secret file that blocks putting it back ("" if none).
func (k *keySet) markUndone(why UndoneReason, blockedBy string) {
	k.undone, k.undoneWhy, k.undoneBy = true, why, blockedBy
}

// restored records that restoreUpgrade wrote the key copy back to vlt.age,
// and returns what it wrote: the key copy's key, if held, becomes the
// vault key, and the X25519 vault key the retired key.
func (k *keySet) restored() []byte {
	if k.pqKey != nil {
		k.vault, k.retired, k.pqKey = k.pqKey, k.vault, nil
	}
	wrapped := k.restoreKey
	k.restoreKey, k.oldKeyUnverified = nil, false
	return wrapped
}
