package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"fyne.io/fyne/v2/test"

	"github.com/heyjdp/vlt/internal/store"
	"github.com/heyjdp/vlt/internal/testutil"
)

// fakeSecrets is a secretStore held in memory: the second adapter behind
// vaultSecrets, beside *store.Store. It keeps the store's contract where
// the main view depends on it: one secret per file (SecretID), Create
// never overwriting, Update refusing a file held by a differently named
// secret, each refusal an *store.ExistsError holding what is there, names
// trimmed and groups labelled in place, and fresh copies handed out. Its
// methods may be called from any goroutine.
//
// It is not the store elsewhere, so a test must not rely on these: Update
// on a damaged file returns ErrSecretNotFound (the store returns the read
// or decrypt error), Update doesn't validate the name, and a refused
// Create doesn't stamp ModifiedAt (the store seals before writing).
type fakeSecrets struct {
	mu sync.Mutex
	// order is the files in the order they were first written; held their
	// secrets, and damaged the files that can't be read.
	order   []store.SecretID
	held    map[store.SecretID]*store.Secret
	damaged map[store.SecretID]damagedFile
	// loadErr, if set, is what Contents fails with.
	loadErr error
}

var _ secretStore = (*fakeSecrets)(nil)

// newFakeSecrets returns a fake vault holding copies of secrets.
func newFakeSecrets(t *testing.T, secrets ...*store.Secret) *fakeSecrets {
	t.Helper()
	f := &fakeSecrets{held: make(map[store.SecretID]*store.Secret), damaged: make(map[store.SecretID]damagedFile)}
	for _, s := range secrets {
		if err := f.Create(t.Context(), cloneSecret(s)); err != nil {
			t.Fatalf("fakeSecrets: Create %q: %v", s.Name, err)
		}
	}
	return f
}

// cloneSecret returns a copy of s that shares nothing with it.
func cloneSecret(s *store.Secret) *store.Secret {
	c := *s
	c.Tags = slices.Clone(s.Tags)
	return &c
}

// Create adds a copy of secret, refusing a taken file.
func (f *fakeSecrets) Create(ctx context.Context, secret *store.Secret) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sn, err := store.NewSecretName(secret.Name)
	if err != nil {
		return err
	}
	secret.Name, secret.Group = sn.String(), store.GroupLabel(secret.Group)
	f.mu.Lock()
	defer f.mu.Unlock()
	id := secret.ID()
	if err := f.takenLocked(id); err != nil {
		return err
	}
	f.order = append(f.order, id)
	f.held[id] = cloneSecret(secret)
	return nil
}

// takenLocked returns the refusal for writing a new secret to id, or nil
// if the file is free.
func (f *fakeSecrets) takenLocked(id store.SecretID) error {
	if d, ok := f.damaged[id]; ok {
		return &store.ExistsError{ReadErr: d.why}
	}
	if s, ok := f.held[id]; ok {
		return &store.ExistsError{Existing: cloneSecret(s)}
	}
	return nil
}

// Update replaces the secret stored under secret's name, keeping when it
// was created.
func (f *fakeSecrets) Update(ctx context.Context, secret *store.Secret) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name := strings.TrimSpace(secret.Name)
	f.mu.Lock()
	defer f.mu.Unlock()
	id := (&store.Secret{Name: name, Group: secret.Group}).ID()
	existing, ok := f.held[id]
	if !ok {
		return store.ErrSecretNotFound
	}
	if strings.TrimSpace(existing.Name) != name {
		return &store.ExistsError{Existing: cloneSecret(existing)}
	}
	secret.Name, secret.Group, secret.CreatedAt = name, store.GroupLabel(secret.Group), existing.CreatedAt
	f.held[id] = cloneSecret(secret)
	return nil
}

// Delete removes the secret named name in group.
func (f *fakeSecrets) Delete(ctx context.Context, name, group string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	id := (&store.Secret{Name: strings.TrimSpace(name), Group: group}).ID()
	if _, ok := f.held[id]; !ok {
		return store.ErrSecretNotFound
	}
	delete(f.held, id)
	f.order = slices.DeleteFunc(f.order, func(o store.SecretID) bool { return o == id })
	return nil
}

// Contents returns copies of the secrets held, in the order first written,
// and the damaged files as unreadable paths.
func (f *fakeSecrets) Contents(ctx context.Context) (store.Contents, error) {
	if err := ctx.Err(); err != nil {
		return store.Contents{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.loadErr != nil {
		return store.Contents{}, f.loadErr
	}
	var c store.Contents
	for _, id := range f.order {
		if s, ok := f.held[id]; ok {
			c.Secrets = append(c.Secrets, cloneSecret(s))
		}
	}
	for _, d := range f.damaged {
		c.Unreadable = append(c.Unreadable, d.path)
	}
	slices.Sort(c.Unreadable)
	return c, nil
}

// get returns a copy of the secret named name in group, or nil.
func (f *fakeSecrets) get(name, group string) *store.Secret {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.held[(&store.Secret{Name: name, Group: group}).ID()]
	if !ok {
		return nil
	}
	return cloneSecret(s)
}

// count is how many secrets the fake holds.
func (f *fakeSecrets) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.held)
}

// damagedFile is a file in the fake vault that can't be read: where it
// is, as Contents names it, and why.
type damagedFile struct {
	path string
	why  error
}

// damage makes the file of the secret named name in group one that can't
// be read, for why; Contents names it group/name.age.
func (f *fakeSecrets) damage(name, group string, why error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.damaged[(&store.Secret{Name: name, Group: group}).ID()] = damagedFile{path: group + "/" + name + ".age", why: why}
}

// failLoads makes Contents fail with err (nil: succeed again).
func (f *fakeSecrets) failLoads(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadErr = err
}

// newFakeView builds a main view, as newView does, over a fake vault
// holding secrets (a fakeVault for Settings), and lets its first load
// finish. The fixture's store and dir are unset; its fake is the vault.
func newFakeView(t *testing.T, secrets ...*store.Secret) *viewFixture {
	t.Helper()
	fake := newFakeSecrets(t, secrets...)
	f := assembleView(t, nil, fake, fakeVault{}, "")
	f.fake = fake
	return f
}

// What holds a taken file is read once, the same way for every caller:
// the secret's own name, another name sharing its file, or a file that
// can't be read.
func TestVaultSecrets_ATakenFileSaysWhatHoldsIt(t *testing.T) {
	tests := []struct {
		name   string
		write  func(vs *vaultSecrets, c secretChange)
		want   takenBy
		holder string
	}{
		{"creating under a name in use", func(vs *vaultSecrets, c secretChange) {
			vs.create(testutil.PasswordSecret("GitHub Key", "y", "work"), c, func() {})
		}, takenBySameName, "GitHub Key"},
		{"creating under a name sharing its file", func(vs *vaultSecrets, c secretChange) {
			vs.create(testutil.PasswordSecret("github-key", "y", "work"), c, func() {})
		}, takenByOtherName, "GitHub Key"},
		{"updating a file now held by another name", func(vs *vaultSecrets, c secretChange) {
			vs.update(testutil.PasswordSecret("GITHUB KEY", "y", "work"), c, func() {})
		}, takenByOtherName, "GitHub Key"},
		{"creating over a file that can't be read", func(vs *vaultSecrets, c secretChange) {
			vs.create(testutil.PasswordSecret("damaged", "y", "work"), c, func() {})
		}, takenUnreadable, ""},
	}
	// Each case runs on the fake and on a real vault, so the fake can't
	// drift from the store where the main view's tests rely on it.
	adapters := []struct {
		name string
		new  func(t *testing.T) secretStore
	}{
		{"fake", func(t *testing.T) secretStore {
			fake := newFakeSecrets(t, testutil.PasswordSecret("GitHub Key", "x", "work"))
			fake.damage("damaged", "work", errors.New("not age"))
			return fake
		}},
		{"store", func(t *testing.T) secretStore {
			s := openTestStore(t)
			if err := s.Create(context.Background(), testutil.PasswordSecret("GitHub Key", "x", "work")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(s.Dir(), "work", "damaged.age"), []byte("not age"), 0o600); err != nil {
				t.Fatal(err)
			}
			return s
		}},
	}
	for _, a := range adapters {
		for _, tt := range tests {
			t.Run(a.name+"/"+tt.name, func(t *testing.T) {
				test.NewTempApp(t)
				vs := newVaultSecrets(a.new(t), testOps(t, inlineRunner()))
				var got *fileTaken

				tt.write(vs, secretChange{
					taken:  func(ft fileTaken) { got = &ft },
					failed: func(err error) { t.Fatalf("a taken file must be told to taken, not failed: %v", err) },
				})

				if got == nil || got.by != tt.want {
					t.Fatalf("taken = %+v, want by %d", got, tt.want)
				}
				switch {
				case got.holder != nil && got.holder.Name != tt.holder:
					t.Fatalf("held by %q, want %q", got.holder.Name, tt.holder)
				case got.holder == nil && (tt.holder != "" || got.readErr == nil):
					t.Fatalf("only an unreadable file has no holder, and it says why: %+v", got)
				}
			})
		}
	}
}
