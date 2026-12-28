package ui

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/heyjdp/vlt/internal/testutil"
)

// failingReader yields n bytes, then fails.
func failingReader(n int) io.Reader {
	return io.MultiReader(bytes.NewReader(make([]byte, n)), iotest.ErrReader(errors.New("disk went away")))
}

func TestReadImport(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		r       io.Reader
		wantLen int
		wantErr bool
	}{
		{"empty file", strings.NewReader(""), 0, false},
		{"exactly the limit", bytes.NewReader(make([]byte, maxFileSize)), maxFileSize, false},
		{"one byte over", bytes.NewReader(make([]byte, maxFileSize+1)), 0, true},
		{"read error part-way", failingReader(1000), 0, true},
		{"read error at once", iotest.ErrReader(errors.New("boom")), 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			data, err := readImport(tt.r)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %d bytes", len(data))
				}
				return
			}
			if err != nil || len(data) != tt.wantLen {
				t.Fatalf("got %d bytes, err %v; want %d bytes", len(data), err, tt.wantLen)
			}
		})
	}
}

func TestReadImport_OverLimitIsErrFileTooLarge(t *testing.T) {
	t.Parallel()
	if _, err := readImport(bytes.NewReader(make([]byte, maxFileSize+1))); !errors.Is(err, errFileTooLarge) {
		t.Fatalf("expected errFileTooLarge, got %v", err)
	}
}

// fakeURIReader is a fyne.URIReadCloser over an io.Reader.
type fakeURIReader struct {
	io.Reader
	uri    fyne.URI
	closed bool
}

func (f *fakeURIReader) URI() fyne.URI { return f.uri }
func (f *fakeURIReader) Close() error  { f.closed = true; return nil }

func TestPrepareImport_ReadErrorClosesAndFails(t *testing.T) {
	t.Parallel()
	r := &fakeURIReader{Reader: failingReader(4096), uri: storage.NewFileURI("/tmp/id_rsa")}

	if _, err := prepareImport(r); err == nil {
		t.Fatal("a read error must fail the import")
	}
	if !r.closed {
		t.Fatal("the file must be closed even when reading fails")
	}
}

func TestPrepareImport_EncodesAndDigests(t *testing.T) {
	t.Parallel()
	r := &fakeURIReader{Reader: strings.NewReader("abc"), uri: storage.NewFileURI("/tmp/notes.txt")}

	f, err := prepareImport(r)
	if err != nil {
		t.Fatal(err)
	}
	if f.name != "notes.txt" || f.encoded != "YWJj" || f.size != 3 {
		t.Fatalf("unexpected import: %+v", f)
	}
	if f.digest != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("unexpected digest %s", f.digest)
	}
}

func TestFileOps_FailingImportSavesNothing(t *testing.T) {
	f := newView(t)
	r := &fakeURIReader{Reader: failingReader(4096), uri: storage.NewFileURI("/tmp/id_rsa")}
	f.importFile(t, r)

	secrets, err := f.store.Contents(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(secrets.Secrets) != 0 || len(f.listed()) != 0 {
		t.Fatal("a failed read must not save anything")
	}
}

// fakeWriter is an io.WriteCloser whose Close can fail. It keeps the
// slices it was given (not copies), so a test can see them wiped.
type fakeWriter struct {
	bytes.Buffer
	closeErr error
	closed   bool
	given    [][]byte
}

func (w *fakeWriter) Write(p []byte) (int, error) {
	w.given = append(w.given, p)
	return w.Buffer.Write(p)
}

func (w *fakeWriter) Close() error { w.closed = true; return w.closeErr }

func TestWriteExport(t *testing.T) {
	t.Parallel()

	ok := &fakeWriter{}
	data := []byte("secret file")
	n, err := writeExport(ok, data)
	if err != nil || n != 11 || ok.String() != "secret file" || !ok.closed {
		t.Fatalf("writeExport = %d, %v; wrote %q, closed %v", n, err, ok.String(), ok.closed)
	}

	failing := &fakeWriter{closeErr: errors.New("disk full")}
	if _, err := writeExport(failing, []byte("x")); err == nil {
		t.Fatal("a failed close must be reported")
	}
}

func TestFileOps_FailingImportShowsErrorNotGroupForm(t *testing.T) {
	f := newView(t)
	f.importFile(t, &fakeURIReader{Reader: failingReader(10), uri: storage.NewFileURI("/tmp/x")})

	top := f.window.Canvas().Overlays().Top()
	if top == nil {
		t.Fatal("a failed import should show an error dialog")
	}
	if findType[*widget.SelectEntry](top) != nil {
		t.Fatal("a failed import must not ask for a group")
	}
}

// closeFailingReader reads fine but fails to close.
type closeFailingReader struct{ fakeURIReader }

func (r *closeFailingReader) Close() error { return errors.New("close failed") }

func TestPrepareImport_CloseErrorFails(t *testing.T) {
	t.Parallel()
	r := &closeFailingReader{fakeURIReader{Reader: strings.NewReader("abc"), uri: storage.NewFileURI("/tmp/x")}}
	if _, err := prepareImport(r); err == nil {
		t.Fatal("a failed close must fail the import")
	}
}

// writeFailingWriter fails every write, after keeping what it was given.
type writeFailingWriter struct{ fakeWriter }

func (w *writeFailingWriter) Write(p []byte) (int, error) {
	w.given = append(w.given, p)
	return 0, errors.New("disk full")
}

func TestWriteExport_WriteErrorIsReported(t *testing.T) {
	t.Parallel()
	w := &writeFailingWriter{}
	if _, err := writeExport(w, []byte("secret")); err == nil || !w.closed {
		t.Fatalf("a failed write must be reported (got %v) and the file closed (%v)", err, w.closed)
	}
}

// fakeURIWriter is a file to export to that is not on the local disk (a
// "mem" URI), so the export writes it directly and a test sees the bytes.
type fakeURIWriter struct {
	fakeWriter
	uri fyne.URI
}

func (w *fakeURIWriter) URI() fyne.URI { return w.uri }

// memWriter returns a fakeURIWriter for a file named name.
func memWriter(t *testing.T, name string) *fakeURIWriter {
	t.Helper()
	uri, err := storage.ParseURI("mem:///" + name)
	if err != nil {
		t.Fatal(err)
	}
	return &fakeURIWriter{uri: uri}
}

// exportView is a main view over a vault holding one file secret, "notes"
// (notes.txt, "hello").
func exportView(t *testing.T) *viewFixture {
	t.Helper()
	return newView(t, testutil.FileSecret("notes", "notes.txt", "aGVsbG8=", "docs"))
}

func TestApp_ExportAfterLockWritesNothing(t *testing.T) {
	r := newAppRig(t, withSecrets(testutil.FileSecret("notes", "notes.txt", "aGVsbG8=", "docs")))
	r.unlock()
	r.selectSecret(0)
	test.Tap(findButton(r.detail(), "Export File")) // the save dialog stays open
	r.lock()                                        // the save dialog was still open when the vault locked

	w := memWriter(t, "notes.txt")
	r.pick.answerSave(t, w, nil) // a path chosen too late

	if w.Len() != 0 || !w.closed {
		t.Fatalf("an export confirmed after lock must write nothing (wrote %d bytes) and close the file (%v)", w.Len(), w.closed)
	}
}

// A lock while the file is being decoded drops the export: no save dialog
// is asked for and nothing is shown.
func TestFileOps_LockDuringExportDecodeAsksNothing(t *testing.T) {
	f := exportView(t)
	q := f.hold()
	f.selectRow(0)
	f.tap(t, "Export File")

	f.lock() // while the decode is in flight
	q.flush()

	if len(f.pick.saves) != 0 || f.window.Canvas().Overlays().Top() != nil {
		t.Fatalf("an export the lock overtook asked %d save dialogs and showed a dialog: %v", len(f.pick.saves), f.window.Canvas().Overlays().Top() != nil)
	}
}

func TestFileOps_ExportWipesWhatItWrote(t *testing.T) {
	f := exportView(t)
	f.selectRow(0)
	f.tap(t, "Export File")

	out := memWriter(t, "notes.txt")
	if name := f.pick.answerSave(t, out, nil); name != "notes.txt" {
		t.Fatalf("the save dialog suggested %q, want the original file name", name)
	}

	if out.String() != "hello" || !visibleText(f.window.Canvas().Overlays().Top(), "Exported \"notes.txt\" (5 bytes)") {
		t.Fatalf("export wrote %q", out.String())
	}
	for _, p := range out.given {
		if !bytes.Equal(p, make([]byte, len(p))) {
			t.Fatal("the decoded file must be wiped once it is written")
		}
	}
}

// The decoded file is wiped whichever way an export ends.
func TestFileOps_ExportWipesThePlaintextWhicheverWayItEnds(t *testing.T) {
	tests := []struct {
		name string
		end  func(t *testing.T, f *viewFixture)
	}{
		{"cancelled", func(t *testing.T, f *viewFixture) { f.pick.answerSave(t, nil, nil) }},
		{"the save dialog fails", func(t *testing.T, f *viewFixture) {
			f.pick.answerSave(t, nil, errors.New("no such folder"))
		}},
		{"locked with the dialog open", func(_ *testing.T, f *viewFixture) { f.lock() }},
		{"the write fails", func(t *testing.T, f *viewFixture) {
			f.pick.answerSave(t, &writeFailingURIWriter{fakeURIWriter: *memWriter(t, "out.txt")}, nil)
		}},
		{"written", func(t *testing.T, f *viewFixture) { f.pick.answerSave(t, memWriter(t, "out.txt"), nil) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := exportView(t)
			data := []byte("decoded file content")

			f.view.files.exportDecoded("n", "out.txt", data)
			tt.end(t, f)

			if !bytes.Equal(data, make([]byte, len(data))) {
				t.Fatalf("%s: the decoded file must be wiped", tt.name)
			}
		})
	}
}

func TestFileOps_ExportRefusesASecretThatIsNotAFile(t *testing.T) {
	f := exportView(t)

	f.view.files.ExportFile(testutil.PasswordSecret("gh", "x", "work"))

	if text := dialogText(t, f.window); !strings.Contains(text, `Couldn't export "gh": it is not a file secret`) {
		t.Fatalf("error dialog says %q", text)
	}
	if len(f.pick.saves) != 0 {
		t.Fatal("a secret that is not a file must not ask where to save")
	}
}

// A failure to save an imported file other than the name being taken is
// shown in words, with no question about replacing.
func TestFileOps_ImportThatFailsToSaveSaysWhy(t *testing.T) {
	f := exportView(t)
	secret := testutil.FileSecret(strings.Repeat("n", 300), "big.txt", "aGVsbG8=", "docs")

	f.view.files.importSecret(secret, importedFile{})

	text := dialogText(t, f.window)
	if !strings.Contains(text, "Couldn't import") || !strings.Contains(text, "255") {
		t.Fatalf("error dialog says %q, want why the import failed", text)
	}
	if findButton(f.window.Canvas().Overlays().Top(), "Yes") != nil {
		t.Fatal("a failed import must not ask to replace anything")
	}
}

// writeFailingURIWriter is a fakeURIWriter whose writes fail.
type writeFailingURIWriter struct{ fakeURIWriter }

func (w *writeFailingURIWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestApp_LockDismissesOpenDialogs(t *testing.T) {
	r := newAppRig(t)
	w := r.window
	r.unlock()

	dialog.ShowInformation("open", "a dialog left open", w)
	r.lock()

	if w.Canvas().Overlays().Top() != nil {
		t.Fatal("locking must dismiss dialogs left open in the session")
	}
}

// An import, an import that replaces, a save and a delete all change the
// vault's secrets, so one never starts while another runs: it is refused,
// the status bar asks the user to wait, and the vault keeps the change
// already running alone.
func TestMainView_ImportsAndSecretChangesRunOneAtATime(t *testing.T) {
	idRSA := func(content string) *fakeURIReader {
		return &fakeURIReader{Reader: strings.NewReader(content), uri: storage.NewFileURI("/tmp/id_rsa")}
	}
	// importInto imports id_rsa (content) and answers the group question
	// with keys, up to the press of Import.
	importInto := func(t *testing.T, f *viewFixture, content string) {
		t.Helper()
		f.importFile(t, idRSA(content))
		test.Type(dialogEntry(t, f.window), "keys")
	}
	tests := []struct {
		name string
		// running starts one change and leaves it in flight (held);
		// overlapping then asks for a second.
		running, overlapping func(t *testing.T, f *viewFixture)
		// kept checks the vault after both, once the first has run.
		kept func(t *testing.T, f *viewFixture)
	}{
		{
			name: "an import while a save runs",
			running: func(t *testing.T, f *viewFixture) {
				importInto(t, f, "k") // the group question left open
				f.hold()
				f.selectRow(0)
				formEntries(f.view.detail)[1].SetText("new")
				f.tap(t, "Save")
			},
			overlapping: func(t *testing.T, f *viewFixture) { test.Tap(dialogButton(t, f.window, "Import")) },
			kept: func(t *testing.T, f *viewFixture) {
				if _, err := f.store.Get(t.Context(), "id_rsa", "keys"); err == nil {
					t.Error("the refused import must not be saved")
				}
			},
		},
		{
			name: "a save while an import runs",
			running: func(t *testing.T, f *viewFixture) {
				f.selectRow(0)
				formEntries(f.view.detail)[1].SetText("new")
				importInto(t, f, "k")
				f.hold()
				test.Tap(dialogButton(t, f.window, "Import"))
			},
			overlapping: func(t *testing.T, f *viewFixture) { f.tap(t, "Save") },
			kept: func(t *testing.T, f *viewFixture) {
				if got, err := f.store.Get(t.Context(), "gh", "work"); err != nil || got.Value != "old" {
					t.Errorf("the refused save must not be saved: %+v, %v", got, err)
				}
			},
		},
		{
			name: "an import that replaces while a delete runs",
			running: func(t *testing.T, f *viewFixture) {
				importInto(t, f, "v1")
				test.Tap(dialogButton(t, f.window, "Import"))
				test.Tap(dialogButton(t, f.window, "OK")) // the completion message
				importInto(t, f, "v2")
				test.Tap(dialogButton(t, f.window, "Import")) // asks to replace
				f.hold()
				f.selectRow(0) // gh
				f.tap(t, "Delete")
				test.Tap(dialogButton(t, f.window, "Yes"))
			},
			overlapping: func(t *testing.T, f *viewFixture) { test.Tap(dialogButton(t, f.window, "Yes")) }, // replace
			kept: func(t *testing.T, f *viewFixture) {
				if got, err := f.store.Get(t.Context(), "id_rsa", "keys"); err != nil || got.Value != "djE=" { // base64("v1")
					t.Errorf("the refused replace must keep the imported file: %+v, %v", got, err)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newView(t, testutil.PasswordSecret("gh", "old", "work"))
			tt.running(t, f)

			tt.overlapping(t, f)

			if got := f.status.Text; got != waitMessage {
				t.Errorf("the status bar says %q, want %q", got, waitMessage)
			}
			f.held.flush()
			tt.kept(t, f)
		})
	}
}
