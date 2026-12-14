package ui

import (
	"os"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/heyjdp/vlt/internal/store"
)

// vaultPicker lets a start screen (unlock, create or error) open another
// vault. Its box takes a folder or user@host:/path on a server, typed or
// browsed to; when there are recent vaults, its drop-down lists them.
// Choosing one only fills the box: Open (or Enter) opens what the box
// holds. On the error screen the box starts with the location that failed,
// so a server whose address changed is corrected in place. Nothing is
// saved until a vault opens there (Settings.CommitVault).
type vaultPicker struct {
	// entry is the box's text; box is the box shown: recent when there
	// are recent vaults, else entry itself.
	entry      *widget.Entry
	recent     *widget.SelectEntry
	box        fyne.Disableable
	openBtn    *widget.Button
	browseBtn  *widget.Button // nil when browsing isn't offered
	errorLabel *widget.Label
	content    *fyne.Container
}

// pickerPlaceholder is the location box's placeholder.
const pickerPlaceholder = "Folder, or user@host:/path on an SSH server"

// newVaultPicker builds a picker whose box holds current (the location to
// correct, or "" when the screen names it elsewhere) and whose drop-down
// lists recent. If browse is not nil, a folder button calls it with a
// function that puts the folder chosen in the box. use gets the location
// opened.
func newVaultPicker(current string, recent []store.Location, use func(store.Location), browse func(fill func(path string))) *vaultPicker {
	p := &vaultPicker{errorLabel: errorText()}

	var boxObj fyne.CanvasObject
	if len(recent) > 0 {
		options := make([]string, len(recent))
		for i, loc := range recent {
			options[i] = loc.String()
		}
		p.recent = widget.NewSelectEntry(options)
		p.entry, p.box, boxObj = &p.recent.Entry, p.recent, p.recent
	} else {
		p.entry = widget.NewEntry()
		p.box, boxObj = p.entry, p.entry
	}
	p.entry.SetText(current)
	p.entry.SetPlaceHolder(pickerPlaceholder)
	p.entry.OnSubmitted = func(string) { p.submit(use) }

	p.openBtn = widget.NewButton("Open", func() { p.submit(use) })
	buttons := container.NewHBox()
	if browse != nil {
		p.browseBtn = widget.NewButtonWithIcon("", theme.FolderOpenIcon(), func() { browse(p.entry.SetText) })
		buttons.Add(p.browseBtn)
	}
	buttons.Add(p.openBtn)

	label := caption("Open another vault")
	if current != "" {
		label = caption("Vault location")
	}
	p.content = container.NewVBox(label, container.NewBorder(nil, nil, nil, buttons, boxObj), p.errorLabel)
	return p
}

// submit opens the location in the box, or says why it can't.
func (p *vaultPicker) submit(use func(store.Location)) {
	loc, problem := pickedLocation(p.entry.Text)
	if problem != "" {
		p.errorLabel.SetText(problem)
		p.errorLabel.Show()
		return
	}
	use(loc)
}

// pickedLocation parses text typed in the location box, or says, for the
// person, why it can't be used. A local folder
// must be a full path: one relative to vlt's working folder (/ for an app
// started from the Finder) is never what was meant. ~ stands for the home
// folder, as in a terminal. The path is cleaned, so the same folder typed
// two ways is one recent vault.
func pickedLocation(text string) (loc store.Location, problem string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return store.Location{}, "Enter a folder, or user@host:/path on an SSH server"
	}
	loc, err := store.ParseLocation(text)
	if err != nil {
		return store.Location{}, errorMessage("", err)
	}
	if loc.IsRemote() {
		return loc, ""
	}
	path := loc.Path
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, "~"+string(filepath.Separator)) {
		home, err := os.UserHomeDir()
		if err != nil {
			return store.Location{}, errorMessage("Couldn't find your home folder", err)
		}
		path = filepath.Join(home, path[1:])
	}
	if !filepath.IsAbs(path) {
		return store.Location{}, "Enter the folder's full path, such as ~/vault"
	}
	loc.Path = filepath.Clean(path)
	return loc, ""
}

// inputs are the picker's inputs, which its screen disables while busy.
func (p *vaultPicker) inputs() []fyne.Disableable {
	in := []fyne.Disableable{p.box, p.openBtn}
	if p.browseBtn != nil {
		in = append(in, p.browseBtn)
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
