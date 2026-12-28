package ui

import (
	"context"
	"errors"

	"fyne.io/fyne/v2"

	"github.com/heyjdp/vlt/internal/store"
)

// secretStore is where the open vault's secrets are kept: a *store.Store,
// or a test's in-memory fake. Its methods may be called from any
// goroutine.
type secretStore interface {
	// Create adds a new secret, never overwriting: a taken file is refused
	// with a *store.ExistsError.
	Create(ctx context.Context, secret *store.Secret) error
	// Update rewrites a stored secret; a file held by a differently named
	// secret is refused with a *store.ExistsError.
	Update(ctx context.Context, secret *store.Secret) error
	// Delete removes the secret named name in group.
	Delete(ctx context.Context, name, group string) error
	// Contents lists the vault's secrets and the files it couldn't read.
	Contents(ctx context.Context) (store.Contents, error)
}

// vaultSecrets is the one module the main view changes and reads the open
// vault's secrets through. It runs every change to a secret (creating,
// updating, deleting, for a form or an import) on the session's
// operations as a secret change (opSecretChange): one at a time, a second
// refused while one runs, with the status bar asking the user to wait.
// Loading the list is not a change and is not refused. Its methods must be
// called on the Fyne main goroutine; the store is called in the
// background.
type vaultSecrets struct {
	store secretStore
	ops   *operations
}

// newVaultSecrets returns the secrets of the vault s, changed and read
// through ops (the session's operations).
func newVaultSecrets(s secretStore, ops *operations) *vaultSecrets {
	return &vaultSecrets{store: s, ops: ops}
}

// secretChange describes how one change to a secret shows itself while it
// runs and when it fails (see operation). Every field may be left out.
type secretChange struct {
	// doing leads the message when the change fails, unless failed is set.
	doing string
	// progress is shown in the status bar while it runs.
	progress string
	// control (the button that started it) is disabled while it runs.
	control fyne.Disableable
	// taken, if set, is told why creating or updating the secret was
	// refused when its file is taken, instead of the failure being shown
	// as below.
	taken func(fileTaken)
	// failed, if set, shows any other failure instead of the error dialog.
	failed func(error)
}

// takenBy says what holds the file a secret was to be written to.
type takenBy int

const (
	// takenBySameName is a secret with the very same name: creating, the
	// name is in use (an import may offer to replace it).
	takenBySameName takenBy = iota + 1
	// takenByOtherName is a secret whose name differs only in case or
	// punctuation, which shares the file: updating, the file is now held
	// by that secret.
	takenByOtherName
	// takenUnreadable is a file that can't be read, decrypted or placed.
	takenUnreadable
)

// fileTaken is why the vault refused to create or update a secret: its
// file is taken. It is the one reading of store.ExistsError; callers say
// it in their own words.
type fileTaken struct {
	by takenBy
	// holder is the secret in the file; nil when by is takenUnreadable.
	holder *store.Secret
	// readErr says why the file couldn't be read (takenUnreadable).
	readErr error
	// err is the refusal as the store gave it.
	err error
}

// takenFile reads err, from creating or updating secret, as a taken file,
// or reports false if it is another failure. It runs once the store has
// returned: Create has trimmed secret's name by then.
func takenFile(secret *store.Secret, err error) (fileTaken, bool) {
	var exists *store.ExistsError
	if !errors.As(err, &exists) {
		return fileTaken{}, false
	}
	t := fileTaken{holder: exists.Existing, readErr: exists.ReadErr, err: err}
	switch {
	case t.holder == nil:
		t.by = takenUnreadable
	case t.holder.Name == secret.Name:
		t.by = takenBySameName
	default:
		t.by = takenByOtherName
	}
	return t, true
}

// create adds secret to the vault in the background, then calls done on
// the main goroutine. While another secret change runs it does nothing
// (the status bar asks the user to wait).
func (vs *vaultSecrets) create(secret *store.Secret, c secretChange, done func()) {
	vs.change(c, secret, func(ctx context.Context) error { return vs.store.Create(ctx, secret) }, done)
}

// update rewrites secret in the vault in the background, then calls done
// on the main goroutine. While another secret change runs it does nothing.
func (vs *vaultSecrets) update(secret *store.Secret, c secretChange, done func()) {
	vs.change(c, secret, func(ctx context.Context) error { return vs.store.Update(ctx, secret) }, done)
}

// remove deletes the secret named name in group in the background, then
// calls done on the main goroutine. While another secret change runs it
// does nothing.
func (vs *vaultSecrets) remove(name, group string, c secretChange, done func()) {
	vs.change(c, nil, func(ctx context.Context) error { return vs.store.Delete(ctx, name, group) }, done)
}

// change runs work, writing secret (nil for a delete), as a secret change
// described by c.
func (vs *vaultSecrets) change(c secretChange, secret *store.Secret, work func(context.Context) error, done func()) {
	failed := c.failed
	if c.taken != nil {
		failed = func(err error) {
			if t, ok := takenFile(secret, err); ok {
				c.taken(t)
				return
			}
			if c.failed != nil {
				c.failed(err)
				return
			}
			showError(vs.ops.window, c.doing, err)
		}
	}
	start(vs.ops, &operation{
		kind:     opSecretChange,
		doing:    c.doing,
		progress: c.progress,
		control:  c.control,
		failed:   failed,
	},
		func(ctx context.Context) (none, error) { return none{}, work(ctx) },
		func(none) { done() })
}

// load reads the vault's contents in the background, on the session's
// runner, and calls done with them on the main goroutine; a lock first
// drops the result.
func (vs *vaultSecrets) load(done func(store.Contents, error)) {
	background(vs.ops.run, vs.store.Contents, done)
}
