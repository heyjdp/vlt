package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

// unlockCardWidth is the width of the unlock screen's card.
const unlockCardWidth = 360

// UnlockScreen handles passphrase entry for vault unlock.
type UnlockScreen struct {
	window     fyne.Window
	onUnlock   func(passphrase string)
	entry      *widget.Entry
	unlockBtn  *widget.Button
	progress   *widget.ProgressBarInfinite
	errorLabel *widget.Label
	picker     *vaultPicker // nil when the location is fixed
	content    *fyne.Container
}

// NewUnlockScreen creates a passphrase entry screen for the vault at
// location, which it names so a vault on a server is never mistaken for a
// local one. If picker is not nil, it is shown below, to open another
// vault instead.
func NewUnlockScreen(window fyne.Window, location string, onUnlock func(passphrase string), picker *vaultPicker) *UnlockScreen {
	s := &UnlockScreen{
		window:   window,
		onUnlock: onUnlock,
		picker:   picker,
	}

	s.entry = widget.NewPasswordEntry()
	s.entry.SetPlaceHolder("Passphrase")
	s.entry.OnSubmitted = func(_ string) {
		s.submit()
	}

	s.errorLabel = errorText()

	s.progress = widget.NewProgressBarInfinite()
	s.progress.Stop()
	s.progress.Hide()

	s.unlockBtn = widget.NewButtonWithIcon("Unlock", lockIcon, func() {
		s.submit()
	})
	s.unlockBtn.Importance = widget.HighImportance

	title := heading("vlt")
	title.Alignment = fyne.TextAlignCenter

	subtitle := muted("Your vault is locked. Enter your passphrase to unlock it.")
	subtitle.Alignment = fyne.TextAlignCenter
	where := caption(displayLocation(location))
	where.Alignment = fyne.TextAlignCenter
	where.Wrapping = fyne.TextWrapBreak

	objects := []fyne.CanvasObject{
		container.NewCenter(brandMark(72)),
		title,
		subtitle,
		where,
		s.entry,
		s.errorLabel,
		s.progress,
		s.unlockBtn,
	}
	if picker != nil {
		objects = append(objects, widget.NewSeparator(), picker.content)
	}
	s.content = centeredCard(unlockCardWidth, objects...)

	return s
}

// Content returns the unlock screen widget.
func (s *UnlockScreen) Content() *fyne.Container {
	return s.content
}

// ShowError displays an error message on the unlock screen.
func (s *UnlockScreen) ShowError(msg string) {
	s.errorLabel.SetText(msg)
	s.errorLabel.Show()
}

// submit hands the passphrase to onUnlock. The entry is cleared as soon as
// it is read (SetText also clears the entry's undo history), so the
// passphrase does not stay in the widget while the vault is open.
func (s *UnlockScreen) submit() {
	passphrase := s.entry.Text
	s.entry.SetText("")
	if passphrase == "" {
		s.ShowError("Passphrase cannot be empty")
		return
	}
	s.errorLabel.Hide()
	s.onUnlock(passphrase)
}

// SetBusy disables input and shows progress while the vault is being opened
// (scrypt takes about a second; migrating an old vault takes longer).
func (s *UnlockScreen) SetBusy(busy bool) {
	if busy {
		s.entry.Disable()
		s.unlockBtn.Disable()
		s.picker.setBusy(true)
		s.errorLabel.Hide()
		s.progress.Show()
		s.progress.Start()
		return
	}
	s.progress.Stop()
	s.progress.Hide()
	s.entry.Enable()
	s.unlockBtn.Enable()
	s.picker.setBusy(false)
}
