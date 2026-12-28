package ui

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/widget"

	"github.com/heyjdp/vlt/internal/crypto"
	"github.com/heyjdp/vlt/internal/store"
)

// maxFileSize is the largest file that can be imported: 10 MiB.
const maxFileSize = 10 * 1024 * 1024

// FileOps handles file import and export operations. Store calls run in the
// background, through the session's operations.
type FileOps struct {
	window     fyne.Window
	vaultStore *store.Store
	log        *slog.Logger
	ops        *operations
	groups     func() []string
	onSaved    func(*store.Secret)
}

// newFileOps creates the main view's file import and export over d.store,
// run through d.ops. groups supplies group suggestions and onSaved is called
// with each imported secret.
func newFileOps(d *mainViewDeps, groups func() []string, onSaved func(*store.Secret)) *FileOps {
	return &FileOps{
		window:     d.window,
		vaultStore: d.store,
		log:        d.log,
		ops:        d.ops,
		groups:     groups,
		onSaved:    onSaved,
	}
}

// errFileTooLarge is returned for imports over maxFileSize.
var errFileTooLarge = errors.New("file exceeds the maximum size of 10 MiB")

// ImportFile asks for a file and imports it as a file secret.
func (fo *FileOps) ImportFile() {
	fo.ops.pickFile(fo.processImport)
}

// importedFile is a file read for import, ready to become a file secret.
type importedFile struct {
	name    string
	mime    string
	encoded string // base64
	digest  string // hex SHA-256 of the file's bytes, shown to the user
	size    int
}

// readImport reads all of r, up to maxFileSize bytes. Any read error is
// returned rather than treated as end of file, so a failure part-way
// through can never import a truncated file.
// Bytes already read are wiped before an error is returned.
func readImport(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxFileSize+1))
	if err != nil {
		crypto.Wipe(data)
		return nil, err
	}
	if len(data) > maxFileSize {
		crypto.Wipe(data)
		return nil, errFileTooLarge
	}
	return data, nil
}

// prepareImport reads and closes the file behind reader, detects its MIME
// type, base64-encodes it and computes its SHA-256, then wipes the raw bytes.
// It runs in the background: a 10 MiB read plus encoding must not block the
// UI.
func prepareImport(reader fyne.URIReadCloser) (importedFile, error) {
	name := importName(reader)
	data, err := readImport(reader)
	closeErr := reader.Close()
	if err != nil {
		return importedFile{}, err
	}
	if closeErr != nil {
		crypto.Wipe(data)
		return importedFile{}, closeErr
	}

	sum := sha256.Sum256(data)
	f := importedFile{
		name:    name,
		mime:    http.DetectContentType(data),
		encoded: base64.StdEncoding.EncodeToString(data),
		digest:  hex.EncodeToString(sum[:]),
		size:    len(data),
	}
	crypto.Wipe(data)
	return f, nil
}

// importName is the name of the file behind reader, which an imported file
// secret is given.
func importName(reader fyne.URIReadCloser) string {
	return filepath.Base(reader.URI().Name())
}

// processImport reads the file in the background, then asks for a group and
// saves it. A read error or an oversized file is reported and nothing is
// saved.
func (fo *FileOps) processImport(reader fyne.URIReadCloser) {
	start(fo.ops, &operation{doing: fmt.Sprintf("Couldn't import %q", importName(reader))},
		func(context.Context) (importedFile, error) { return prepareImport(reader) },
		fo.askGroup)
}

// askGroup asks which group an imported file belongs to, then saves it.
func (fo *FileOps) askGroup(f importedFile) {
	groupEntry := widget.NewSelectEntry(fo.groups())
	groupEntry.SetPlaceHolder("Group (e.g. work, personal)")

	fo.ops.confirm(&question{
		title:   "Import File — Select Group",
		content: widget.NewForm(widget.NewFormItem("Group", groupEntry)),
		confirm: "Import",
		dismiss: "Cancel",
	}, func() {
		now := time.Now().UTC()
		secret := &store.Secret{
			Version:          1,
			Type:             store.TypeFile,
			Name:             f.name,
			Group:            matchGroup(groupEntry.Text, fo.groups()),
			CreatedAt:        now,
			ModifiedAt:       now,
			OriginalFilename: f.name,
			MIMEType:         f.mime,
			Encoding:         "base64",
			Value:            f.encoded,
		}
		fo.importSecret(secret, f)
	})
}

// importSecret creates an imported file secret in the background, asking
// before replacing an existing one. The store's refusal carries the secret
// already there, so asking needs no second read of the vault. Like a save
// or delete it is a secret change: one already running refuses it.
func (fo *FileOps) importSecret(secret *store.Secret, f importedFile) {
	start(fo.ops, &operation{kind: opSecretChange, failed: func(err error) {
		var exists *store.ExistsError
		if errors.As(err, &exists) {
			fo.askReplace(secret, exists, f)
			return
		}
		showError(fo.window, fmt.Sprintf("Couldn't import %q", secret.Name), err)
	}},
		func(ctx context.Context) (none, error) { return none{}, fo.vaultStore.Create(ctx, secret) },
		func(none) { fo.importDone(secret, f) })
}

// askReplace asks before overwriting the secret that holds an import's
// file. If that file can't be read, or is held by a differently named
// secret (same SecretID), replacing is refused and the user is told why.
// The replace is a secret change: one already running refuses it.
func (fo *FileOps) askReplace(secret *store.Secret, exists *store.ExistsError, f importedFile) {
	existing := exists.Existing
	if existing == nil {
		showError(fo.window,
			fmt.Sprintf("Couldn't import %q: the file already stored under that name in group %q can't be read", secret.Name, secret.Group),
			fmt.Errorf("%w. vlt leaves that file alone; rename the file and import again", exists.ReadErr))
		return
	}
	if existing.Name != secret.Name {
		showError(fo.window, fmt.Sprintf("Couldn't import %q", secret.Name),
			fmt.Errorf("its filename is already used by %q in group %q; rename the file and import again", existing.Name, secret.Group))
		return
	}
	fo.ops.confirm(&question{
		title:   "Secret already exists",
		message: fmt.Sprintf("A %s secret named %q already exists in group %q.\nReplace it with the imported file?", existing.Type, secret.Name, secret.Group),
	}, func() {
		start(fo.ops, &operation{kind: opSecretChange, doing: fmt.Sprintf("Couldn't replace %q", secret.Name)},
			func(ctx context.Context) (none, error) { return none{}, fo.vaultStore.Update(ctx, secret) },
			func(none) { fo.importDone(secret, f) })
	})
}

// importDone logs and reports a successful import, including the file's
// SHA-256 so the user can check it, and updates the list.
func (fo *FileOps) importDone(secret *store.Secret, f importedFile) {
	fo.log.Info("file imported", "name", secret.Name, "group", secret.Group, "size", f.size, "mime", secret.MIMEType)
	dialog.ShowInformation("Import Complete",
		fmt.Sprintf("Imported %q to group %q (%s, %d bytes)\nSHA-256: %s", secret.Name, secret.Group, secret.MIMEType, f.size, f.digest),
		fo.window,
	)
	if fo.onSaved != nil {
		fo.onSaved(secret)
	}
}

// ExportFile decodes a file secret in the background, then asks where to
// save it and writes it there (see exportDecoded).
func (fo *FileOps) ExportFile(secret *store.Secret) {
	if secret.Type != store.TypeFile {
		showError(fo.window, fmt.Sprintf("Couldn't export %q", secret.Name), errors.New("it is not a file secret"))
		return
	}
	// Copy what the background work needs: the list's *Secret may be
	// rewritten by a save on the main goroutine meanwhile.
	encoded, name, filename := secret.Value, secret.Name, secret.OriginalFilename

	// If the vault locks before the decoded file is delivered, it is wiped
	// there (crypto.Wipe as release); once delivered, exportDecoded owns it.
	startOwned(fo.ops, &operation{doing: fmt.Sprintf("Couldn't export %q", name)},
		func(context.Context) ([]byte, error) { return base64.StdEncoding.DecodeString(encoded) },
		func(data []byte) { fo.exportDecoded(name, filename, data) },
		crypto.Wipe)
}

// exportDecoded asks where to save data, the decoded file of the secret
// name, and writes it there in the background, suggesting filename. It is
// given data once decoding is delivered (a lock before that wipes it
// instead, see ExportFile), owns it from then on and wipes it whichever way
// the export ends: cancelled, the save dialog failing, the vault locking
// while the dialog is open (nothing is written after a lock), or the write
// finishing or failing.
func (fo *FileOps) exportDecoded(name, filename string, data []byte) {
	doing := fmt.Sprintf("Couldn't export %q", name)
	fo.ops.pickSave(filename, doing, func(w fyne.URIWriteCloser) {
		if w == nil {
			crypto.Wipe(data)
			return
		}
		start(fo.ops, &operation{doing: doing},
			func(context.Context) (int, error) {
				defer crypto.Wipe(data)
				return fo.writeFile(w, data)
			},
			func(n int) {
				fo.log.Info("file exported", "name", name, "size", n)
				dialog.ShowInformation("Export Complete",
					fmt.Sprintf("Exported %q (%d bytes)", filename, n),
					fo.window,
				)
			})
	})
}

// writeFile writes data to the file w names (see writePrivateExport). A
// failed write removes the partial file where possible, because the
// destination was already truncated.
func (fo *FileOps) writeFile(w fyne.URIWriteCloser, data []byte) (int, error) {
	n, err := fo.writePrivateExport(w, data)
	if err != nil {
		if delErr := storage.Delete(w.URI()); delErr != nil && !errors.Is(delErr, fs.ErrNotExist) {
			return 0, fmt.Errorf("%w (the file at %s may be incomplete)", err, filepath.FromSlash(w.URI().Path()))
		}
	}
	return n, err
}

// writePrivateExport writes data to the file w names; the caller wipes
// data afterwards. A
// local file on Unix is written so only the user can read it: the save
// dialog has already created it with the user's umask (often readable by
// everyone), and anyone who opened it since could read through that
// handle. So data goes to a new 0600 temp file in the same folder, which is
// renamed over the file; a planted file or symlink is replaced, never
// followed, and a failed export removes only the temp file. If the user may
// not add files to the folder, the existing file is made private and
// written in place, or not at all if it can't be (it may be another
// user's). Windows has no Unix modes (the folder's ACL applies), and other
// schemes are written as given.
func (fo *FileOps) writePrivateExport(w fyne.URIWriteCloser, data []byte) (int, error) {
	if w.URI().Scheme() != "file" || runtime.GOOS == "windows" {
		return writeExport(w, data)
	}
	path := w.URI().Path()
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".vlt-export-*")
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			err = os.Chmod(path, 0o600)
			if err == nil {
				fo.log.Info("export written in place: the folder takes no new files")
				return writeExport(w, data)
			}
		}
		_ = w.Close()
		return 0, fmt.Errorf("write privately: %w", err)
	}
	if err := w.Close(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return 0, fmt.Errorf("close: %w", err)
	}
	n, err := writeExport(syncOnClose{tmp}, data)
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return 0, err
	}
	syncFolder(dir)
	return n, nil
}

// syncFolder flushes a folder's entries, so a rename into it survives a
// crash. It is best effort: an export already reported as written is not
// failed afterwards.
func syncFolder(dir string) {
	d, err := os.Open(dir) //nolint:gosec // the folder the user picked in the save dialog
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

// syncOnClose flushes a file to disk before closing it, so a renamed export
// is complete even after a crash.
type syncOnClose struct{ *os.File }

// Close syncs and closes the file; it closes it even if the sync fails.
func (f syncOnClose) Close() error {
	if err := f.Sync(); err != nil {
		_ = f.File.Close()
		return fmt.Errorf("sync: %w", err)
	}
	return f.File.Close()
}

// writeExport writes data to w and closes it. A failed close is reported,
// since it can mean the data never reached the disk.
func writeExport(w io.WriteCloser, data []byte) (int, error) {
	_, writeErr := w.Write(data)
	closeErr := w.Close()
	if writeErr != nil {
		return 0, fmt.Errorf("write: %w", writeErr)
	}
	if closeErr != nil {
		return 0, fmt.Errorf("close: %w", closeErr)
	}
	return len(data), nil
}
