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
	// It is set only together with undoneWhy; clearing it leaves undoneWhy
	// and undoneBy as they were, and UpgradeReport ignores them then.
	undone bool
	// undoneWhy says why the upgrade is undone, while undone is set.
	undoneWhy UndoneReason
	// undoneBy is the secret file that stopped an upgrade being put back
	// (see UpgradeReport.BlockedBy).
	undoneBy string
}
