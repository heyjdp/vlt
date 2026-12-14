package ui

import (
	"slices"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/heyjdp/vlt/internal/store"
)

// vaultPicker lets the unlock and error screens open another vault: one of the recent vaults, or a location typed in its
// box (a folder, or user@host:/path on a server) or browsed to. On the
// error screen the box starts with the location that failed, so a server
// that changed address is corrected in place. use gets the location
// chosen; nothing is saved until a vault opens there
// (Settings.CommitVault).
type vaultPicker struct {
	entry      *widget.Entry
	openBtn    *widget.Button
	browseBtn  *widget.Button
	recent     *widget.Select // nil when there are no recent vaults
	errorLabel *widget.Label
	content    *fyne.Container
}

// newVaultPicker builds a picker offering recent, whose box holds current:
// the location to correct, or "" when it is named elsewhere on the screen.
// A folder button calls browse with a function that puts the folder chosen
// in the box.
func newVaultPicker(current string, recent []store.Location, use func(store.Location), browse func(fill func(path string))) *vaultPicker {
	p := &vaultPicker{errorLabel: errorText()}

	p.entry = widget.NewEntry()
	p.entry.SetText(current)
	p.entry.SetPlaceHolder("Folder, or user@host:/path on an SSH server")
	p.entry.OnSubmitted = func(string) { p.submit(use) }

	p.openBtn = widget.NewButton("Open", func() { p.submit(use) })
	p.browseBtn = widget.NewButtonWithIcon("", theme.FolderOpenIcon(), func() { browse(p.entry.SetText) })
	buttons := container.NewHBox(p.browseBtn, p.openBtn)

	label := caption("Open another vault")
	if current != "" {
		label = caption("Vault location")
	}
	objects := []fyne.CanvasObject{label, container.NewBorder(nil, nil, nil, buttons, p.entry)}
	if p.recent = newRecentVaults(recent, func(loc store.Location) {
		p.errorLabel.Hide()
		use(loc)
	}); p.recent != nil {
		objects = append(objects, p.recent)
	}
	objects = append(objects, p.errorLabel)
	p.content = container.NewVBox(objects...)
	return p
}

// newRecentVaults returns a list of the recent vaults that calls use with
// the one chosen, or nil when there are none.
func newRecentVaults(recent []store.Location, use func(store.Location)) *widget.Select {
	if len(recent) == 0 {
		return nil
	}
	names := make([]string, len(recent))
	for i, loc := range recent {
		names[i] = displayLocation(loc.String())
	}
	sel := widget.NewSelect(names, func(name string) {
		if i := slices.Index(names, name); i >= 0 {
			use(recent[i])
		}
	})
	sel.PlaceHolder = "Recent vaults"
	return sel
}

// submit opens the location in the box, or says why it can't.
func (p *vaultPicker) submit(use func(store.Location)) {
	text := strings.TrimSpace(p.entry.Text)
	if text == "" {
		p.showError("Enter a folder, or user@host:/path on an SSH server")
		return
	}
	loc, err := store.ParseLocation(text)
	if err != nil {
		p.showError(errorMessage("", err))
		return
	}
	p.errorLabel.Hide()
	use(loc)
}

func (p *vaultPicker) showError(msg string) {
	p.errorLabel.SetText(msg)
	p.errorLabel.Show()
}

// inputs are the picker's inputs, which its screen disables while busy.
func (p *vaultPicker) inputs() []fyne.Disableable {
	in := []fyne.Disableable{p.entry, p.browseBtn, p.openBtn}
	if p.recent != nil {
		in = append(in, p.recent)
	}
	return in
}

// setBusy disables the picker while its screen unlocks or creates a vault.
// p may be nil (the location is fixed).
func (p *vaultPicker) setBusy(busy bool) {
	if p == nil {
		return
	}
	for _, in := range p.inputs() {
		if busy {
			in.Disable()
		} else {
			in.Enable()
		}
	}
}
