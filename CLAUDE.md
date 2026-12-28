# CLAUDE.md — Expert Go Development
## Cross-Platform GUI Applications with Fyne

## Philosophy

Write Go that is **correct first, clear second, fast third**. Prefer the standard library over dependencies. Prefer composition over embedding over inheritance. Prefer explicit over implicit. Every package should have a single, well-defined responsibility. Errors are values — handle them at every call site. Code that is never executed is a liability — delete it, don't comment it out.

Go is not Python with braces. Lean into its idioms: small interfaces, explicit error returns, goroutines for concurrency, `context.Context` for cancellation. Never fight the language.

---

## Anti-Patterns to Avoid

| Avoid | Use Instead |
|-------|-------------|
| `go get -u ./...` blindly | `go get <pkg>@<version>` then `go mod tidy` |
| Editing `go.mod` manually to add deps | `go get <pkg>` — let the toolchain manage it |
| `interface{}` everywhere | `any` (Go 1.18+) where truly needed; prefer concrete types |
| Ignoring returned errors | Handle every error; wrap with `fmt.Errorf("context: %w", err)` |
| `panic` for recoverable errors | Return `error`; reserve `panic` for truly unrecoverable state |
| `log.Fatal` / `log.Panic` in libraries | Return errors; only call `os.Exit` in `main` |
| `init()` for stateful side effects | Explicit `New*()` constructors with returned errors |
| Naked `return` in long functions | Named returns only where they genuinely clarify |
| `time.Now()` | `time.Now().UTC()` — always UTC |
| `fmt.Println` / `fmt.Printf` for logging | `log/slog` with structured key-value pairs |
| Global mutable state | Dependency injection via constructor parameters |
| Goroutine without a done signal | Always pair goroutines with `context.Context` cancellation |
| `sync.WaitGroup` across package boundaries | Return a `<-chan struct{}` or use `errgroup` |
| Unbuffered channels for event queues | Sized channels with documented capacity rationale |
| Copying a `sync.Mutex` | Embed `sync.Mutex` by pointer or use `noCopy` guard |
| `os.Open` without `defer f.Close()` | Always `defer` resource cleanup immediately after open |
| Stringly-typed identifiers | Define named types (`type SecretType string; const TypePassword SecretType = "password"`) |
| Flat package structure | Domain-driven `internal/` sub-packages with clear boundaries |
| `_test.go` files importing internal packages via reflection | Use exported test helpers or `internal/testutil` |
| `fyne.CurrentApp()` for global state | Pass `fyne.App` and `fyne.Window` explicitly |
| Fyne widget mutation off the main goroutine | Always call `widget.Refresh()` from the main goroutine or via `fyne.Do()` |

**Key principles:**
- Always use `go get` and `go mod tidy` to manage dependencies — never edit `go.mod` by hand
- All public types, functions, and constants must have doc comments (`// FuncName does X`)
- Use `context.Context` as the first argument to any function that can block or be cancelled
- Wrap errors at package boundaries with `fmt.Errorf("packagename.FuncName: %w", err)`

---

## Security Tools

| Tool | Purpose | When It Runs |
|------|---------|--------------|
| **shellcheck** | Shell script linting | pre-commit, CI |
| **detect-secrets** | Secret detection in source | pre-commit |
| **actionlint** | GitHub Actions workflow validation | pre-commit, CI |
| **zizmor** | Workflow security audit | pre-commit, CI |
| **govulncheck** | Go dependency CVE scanning | CI, manual |
| **Dependabot** | Automated dependency updates | scheduled |
| **gosec** | Go-specific security linting | golangci-lint, CI |

---

# Stage 1: Planning

Make architectural decisions explicit; for changes that are hard to undo, see 1.1.

## 1.1 Requirements Gathering

Before a change that is hard to undo — the vault file format, the crypto, or anything that touches users' existing vaults — state its inputs, outputs, constraints and failure modes and confirm them with the user, because a mistake there can strand someone's secrets. Other work proceeds without a confirmation step.

## 1.2 Architecture & Package Design

### Think in Layers

```
┌─────────────────────────────────┐
│         Interface Layer         │  cmd/, ui/ — Fyne widgets, CLI
├─────────────────────────────────┤
│         Application Layer       │  Use cases, orchestration, sessions
├─────────────────────────────────┤
│          Domain Layer           │  Core logic, types, rules
├─────────────────────────────────┤
│       Infrastructure Layer      │  Filesystem, crypto, OS services
└─────────────────────────────────┘
```

- Domain layer has **zero** external dependencies.
- Infrastructure adapters implement interfaces defined by the domain.
- Application layer wires domain and infrastructure together.
- Interface layer is thin — parse input, delegate, render output.
- `internal/` packages enforce package boundaries at the compiler level.

### Design Decisions to Make Early

| Decision | Options | Default |
|----------|---------|---------|
| Concurrency model | Goroutines + channels, `sync` primitives, `errgroup` | Goroutines with `context.Context` |
| Configuration | env vars, Fyne Preferences, config file, CLI flags | env vars over Fyne Preferences (`internal/ui/config.go`) |
| Logging | `log/slog` (stdlib, Go 1.21+) | `slog` with a text handler on stderr (`cmd/vlt/main.go`) |
| Error strategy | Wrapped `error` values, sentinel errors, custom types | Wrapped errors at boundaries; sentinel errors for comparison |
| Serialisation | `encoding/json` stdlib | stdlib for JSON; avoid heavy frameworks |
| GUI state | Fyne reactive bindings vs. manual `Refresh()` | explicit `Refresh()`, as the code does; `binding` only where it clearly simplifies |

### Interface Design Principles

- Define interfaces **at the point of use**, not at the point of implementation.
- Keep interfaces **small** — prefer single-method interfaces (`io.Reader`, `io.Writer`).
- Accept interfaces, return concrete types.
- Make invalid states unrepresentable: use named types, const enums, constructor validation.
- Public API surface should be intentionally small. Unexported symbols are the default.

```go
// Good — small, purposeful interface defined where it is consumed
type Decryptor interface {
    Decrypt(ctx context.Context, ciphertext []byte) ([]byte, error)
}

// Good — accept interface, return concrete
func NewStore(d Decryptor, dir string) (*Store, error) { ... }

// Bad — large interface nobody can implement fully
type VaultManager interface {
    List() []Secret
    Get(name string) (*Secret, error)
    Save(s *Secret) error
    Delete(name string) error
    Export(name, path string) error
    Import(path string) (*Secret, error)
    Lock()
    Unlock(passphrase string) error
}
```

## 1.3 Dependency Evaluation

Before adding a dependency, ask:

1. **Is it necessary?** Can the standard library do this in ≤50 lines?
2. **Is it maintained?** Check: last release date, open issue count, bus factor, Go module proxy availability.
3. **Is it safe?** Run `govulncheck` against it. Check for known CVEs.
4. **Is it compatible?** Verify license compatibility. Prefer MIT, BSD, Apache 2.0.
5. **Is it stable?** Prefer modules at v1 or above with a changelog and semver tags.
6. **Does it require CGO?** Avoid CGO unless absolutely necessary — it breaks cross-compilation.

**Approved core dependencies for this project:**

| Package | Purpose | Notes |
|---------|---------|-------|
| `filippo.io/age` | Age encryption/decryption | Native Go, no CGO |
| `fyne.io/fyne/v2` | Cross-platform GUI | Requires OpenGL/Metal |
| `github.com/awnumar/memguard` | Secure in-memory buffers | mlock'd, guard pages |
| `github.com/pkg/sftp` | SFTP vault access | Native Go |

---

# Stage 2: Project Setup

### 2.1 Project Structure

```
vlt/
├── go.mod                       # Module definition — committed
├── go.sum                       # Dependency checksums — committed
├── Makefile
├── README.md
├── CHANGELOG.md
├── LICENSE
├── DESIGN.md
├── .github/
│   └── workflows/
│       └── ci.yml
├── .golangci.yml                # Linter configuration
├── .lefthook.yml                # Pre-commit hook configuration
├── cmd/
│   └── vlt/
│       └── main.go              # Entry point only — wire and run
└── internal/
    ├── crypto/
    │   ├── identity.go          # Passphrase → age identity, memguard zeroing
    │   ├── identity_test.go
    │   ├── vault.go             # Encrypt/decrypt helpers
    │   └── vault_test.go
    ├── store/
    │   ├── secret.go            # Secret types and JSON envelope schema
    │   ├── secret_test.go
    │   ├── store.go             # Directory CRUD operations
    │   └── store_test.go
    ├── ui/
    │   ├── app.go               # Fyne app and window bootstrap
    │   ├── unlock.go            # Passphrase entry screen
    │   ├── list.go              # Secret browser widget (left panel)
    │   ├── detail.go            # Secret view/edit widget (right panel)
    │   └── settings.go          # Settings screen
    ├── totp/
    ├── update/
    └── testutil/
        └── fixtures.go          # Shared test helpers and fake implementations
```

### 2.2 go.mod

`go.mod` is the source of truth for the Go version and dependencies; manage it with `go get` and `go mod tidy`, never by hand. It sets `go 1.26.1` with `toolchain go1.27.5` (a patched Go, which CI's `setup-go` honours via `go-version-file: go.mod`).

### 2.3 Makefile

`Makefile` is the source of truth for every target (build, packaging, release notes, screenshots). The checks, as CI runs them:

```makefile
fmt:  ## Format with the formatters configured in .golangci.yml (gofumpt, goimports)
	golangci-lint fmt ./...

test-race:  ## The tests as CI runs them
	go test -race -shuffle=on -timeout 10m ./...

mod-check:  ## go.mod and go.sum are tidy and match the downloaded modules
	go mod tidy -diff
	go mod verify

workflow-lint:  ## actionlint, zizmor and shellcheck, as CI's workflow-lint job
	actionlint
	zizmor .
	shellcheck packaging/*.sh packaging/*/*.sh

# The checks CI runs, without changing any file.
check: vet lint mod-check test-release-notes workflow-lint test-race vuln
```

### 2.4 golangci-lint Configuration

`.golangci.yml` (golangci-lint v2) is the source of truth. It uses the standard set plus correctness and security linters, not `enable-all`; formatting is a golangci-lint formatter, so `golangci-lint run` also reports unformatted code. Excerpt:

```yaml
version: "2"
linters:
  default: standard
  enable: [bodyclose, dupl, errorlint, gocritic, gosec, misspell, nilerr,
           nolintlint, revive, unconvert, unparam]
  settings:
    nolintlint:
      require-specific: true    # //nolint:<linter>, only for enabled linters
      require-explanation: true # // and why
      allow-unused: false       # dead suppressions are reported
formatters:
  enable: [gofumpt, goimports]
```

### 2.5 lefthook Configuration

```yaml
# .lefthook.yml — hooks check, never rewrite, staged files
pre-commit:
  parallel: true
  commands:
    format:
      glob: "*.go"
      run: golangci-lint fmt --diff ./...
    golangci-lint:
      glob: "*.go"
      run: golangci-lint run ./...
    shellcheck:
      glob: "*.sh"
      run: shellcheck {staged_files}
    actionlint:
      glob: ".github/workflows/*.{yml,yaml}"
      run: actionlint {staged_files}
    zizmor:
      glob: ".github/{dependabot.yml,workflows/*.yml,workflows/*.yaml}"
      run: zizmor {staged_files}
    detect-secrets:
      run: detect-secrets-hook {staged_files}

pre-push:
  commands:
    lint:
      run: golangci-lint run ./...
    test-race:
      run: go test -race -shuffle=on -timeout 10m ./...
    govulncheck:
      run: govulncheck ./...
```

---

# Stage 3: Development

## 3.1 Writing Go Code

### Error Handling Standards

The code blocks in this section and the next are illustrative sketches, not vlt's API: `Store.Get` takes `(ctx, name, group)`, and name validation lives in `internal/store/secret.go`.

Handle every error. Wrap errors at package boundaries with context:

```go
// Good — wraps error with context, preserves chain
func (s *Store) Get(name string) (*Secret, error) {
    data, err := os.ReadFile(s.secretPath(name))
    if err != nil {
        return nil, fmt.Errorf("store.Get %q: %w", name, err)
    }
    // ...
}

// Good — sentinel errors for conditions the caller might check
var ErrSecretNotFound = errors.New("secret not found")
var ErrVaultLocked   = errors.New("vault is locked")

// Good — custom error type with extra context
type DecryptError struct {
    Name   string
    Reason string
}
func (e *DecryptError) Error() string {
    return fmt.Sprintf("decrypt %q: %s", e.Name, e.Reason)
}

// Bad — discarded error
data, _ := os.ReadFile(path)

// Bad — generic error message with no context
return nil, errors.New("failed")
```

### Type and Struct Patterns

```go
// Named type for domain concepts — prevents stringly-typed APIs
type SecretType string

const (
    TypePassword SecretType = "password"
    TypeRecord   SecretType = "record"
    TypeFile     SecretType = "file"
)

// Immutable value object — use unexported fields + constructor validation
type SecretName struct {
    value string
}

func NewSecretName(s string) (SecretName, error) {
    s = strings.TrimSpace(s)
    if s == "" {
        return SecretName{}, errors.New("secret name cannot be empty")
    }
    if len(s) > 255 {
        return SecretName{}, errors.New("secret name exceeds 255 characters")
    }
    return SecretName{value: s}, nil
}

func (n SecretName) String() string { return n.value }
func (n SecretName) Slug() string   { return slugify(n.value) }
```

### Logging with slog

Use structured logging from the start:

```go
import "log/slog"

// Initialised once in cmd/vlt/main.go: a text handler on stderr
logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{ /* see main.go */ }))
slog.SetDefault(logger)

// Use structured key-value pairs, never fmt.Sprintf in log calls
slog.Info("secret saved", "name", name, "type", secretType)
slog.Error("decrypt failed", "name", name, "err", err)

// Pass logger explicitly to avoid global state in library code
type Store struct {
    log *slog.Logger
    // ...
}
```

### Configuration

vlt's own loader is `internal/ui/config.go`; the sketch below shows the shape, not its API.

```go
// Load configuration at the boundary (main), pass inward as struct
type Config struct {
    VaultDir      string
    LockTimeoutMs int
    ClipboardTTLs int
}

func ConfigFromEnv() (*Config, error) {
    dir := os.Getenv("VLT_VAULT_DIR")
    if dir == "" {
        var err error
        dir, err = defaultVaultDir()
        if err != nil {
            return nil, fmt.Errorf("config: %w", err)
        }
    }
    return &Config{
        VaultDir:      dir,
        LockTimeoutMs: envIntOrDefault("VLT_LOCK_TIMEOUT_MS", 300_000),
        ClipboardTTLs: envIntOrDefault("VLT_CLIPBOARD_TTL_S", 30),
    }, nil
}
```

### Concurrency Guidelines

- **Context first.** Pass `context.Context` as the first argument to any function that blocks, does I/O, or can be cancelled.
- **Goroutine ownership.** The goroutine that starts a goroutine is responsible for ensuring it terminates.
- **errgroup for structured concurrency.** `golang.org/x/sync/errgroup` beats a raw WaitGroup when errors matter; it is not a dependency yet, so adding it goes through 1.3.
- **Never close a channel from the reader.** Only the sender closes channels.
- **Protect shared state with sync.Mutex.** Name mutex and the data it protects together; embed immediately above the guarded fields.

```go
import "golang.org/x/sync/errgroup"

func (s *Store) SaveAll(ctx context.Context, secrets []*Secret) error {
    g, ctx := errgroup.WithContext(ctx)
    for _, sec := range secrets {
        g.Go(func() error {
            return s.Save(ctx, sec)
        })
    }
    return g.Wait()
}
```

### Fyne GUI Guidelines

- **Main goroutine only.** All widget creation and mutation must happen on the main goroutine. Use `fyne.Do(func() { ... })` to dispatch from background goroutines.
- **Data binding.** The code refreshes widgets explicitly; reach for `binding.String`, `binding.Bool` etc. only where a binding clearly simplifies the state.
- **Composition over custom widgets.** Reach for `container.NewVBox`, `container.NewHBox`, `container.NewBorder` before writing a custom `fyne.Widget` implementation.
- **Theming.** Use `theme.Color*`, `theme.Text*Size`, `theme.Padding` constants rather than hardcoded values.
- **Custom widgets.** Implement `fyne.Widget` interface: embed `widget.BaseWidget`, implement `CreateRenderer() fyne.WidgetRenderer`.

```go
// Good — background work dispatches back to main goroutine
go func() {
    result, err := store.Get(ctx, name)
    fyne.Do(func() {
        if err != nil {
            dialog.ShowError(err, w)
            return
        }
        detailView.Show(result)
    })
}()

// Bad — widget mutation from background goroutine
go func() {
    result, _ := store.Get(ctx, name)
    label.SetText(result.Name) // DATA RACE — not on main goroutine
}()
```

## 3.2 Git Workflow

### Commit Discipline

- Commits should be atomic: one logical change per commit.
- Write imperative commit messages: `Add vault directory CRUD operations`, not `Added` or `Adds`.
- Use conventional commit prefixes in team contexts: `feat:`, `fix:`, `refactor:`, `test:`, `docs:`, `ci:`, `chore:`.

### Branch Strategy

| Branch | Purpose |
|--------|---------|
| `main` | Always buildable and passing CI. Protected. |
| `feat/<n>` | New feature work |
| `fix/<n>` | Bug fixes |
| `refactor/<n>` | Internal changes, no behaviour change |

Every branch must pass `make check` before merge.

---

# Stage 4: Testing

## 4.1 Testing Strategy

Follow the **testing pyramid**:

```
         ╱╲
        ╱ E2E ╲          Few — slow, integration, user-facing flows
       ╱────────╲
      ╱Integration╲      Some — filesystem, crypto round-trips
     ╱──────────────╲
    ╱   Unit Tests    ╲   Many — fast, isolated, pure functions
   ╱────────────────────╲
```

### What to Test at Each Level

| Level | Tests | Runs Against | Speed |
|-------|-------|--------------|-------|
| **Unit** | Pure functions, types, domain logic | In-memory only | µs–ms |
| **Integration** | Filesystem CRUD, encrypt/decrypt round-trips | Temp directories | ms |
| **E2E / GUI** | Fyne widget interactions via `fyne/test` | Headless renderer | ms–seconds |

### Test File Organisation

```
internal/
├── crypto/
│   ├── identity.go
│   ├── identity_test.go       # Unit tests alongside source
│   ├── vault.go
│   └── vault_test.go
├── store/
│   ├── store.go
│   └── store_test.go          # Integration — uses t.TempDir()
└── testutil/
    └── fixtures.go            # Shared builders and helpers (fakes live beside their tests)
```

## 4.2 Writing Good Tests

### Structure Every Test as Arrange → Act → Assert

Tests use the standard `testing` package (`t.Fatalf`/`t.Errorf`), not testify. `internal/store/store_test.go` shows the shape: arrange in `t.TempDir()` with the `internal/testutil` builders, act once, assert.

### Naming Convention

Test names describe **behaviour**, not implementation:

```go
// Good — describes the expected behaviour
func TestStore_Get_ReturnsErrNotFoundForMissingSecret(t *testing.T) { ... }
func TestIdentity_Zero_ClearsBufferContents(t *testing.T)           { ... }
func TestVault_Decrypt_FailsWithWrongPassphrase(t *testing.T)        { ... }

// Bad — describes implementation
func TestGetFunction(t *testing.T)  { ... }
func TestDecryptReturnsTrue(t *testing.T) { ... }
```

### Table-Driven Tests

Use table-driven tests to cover edge cases without duplicating test bodies:

```go
func TestSecretName_Validation(t *testing.T) {
    t.Parallel()

    tests := []struct {
        name    string
        input   string
        wantErr bool
    }{
        {"valid name",      "GitHub API Key",   false},
        {"empty string",    "",                 true},
        {"only whitespace", "   ",              true},
        {"max slug length", strings.Repeat("a", 251), false}, // 255 minus ".age"
        {"over max length", strings.Repeat("a", 252), true},
    }

    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            t.Parallel()
            _, err := store.NewSecretName(tt.input)
            if (err != nil) != tt.wantErr {
                t.Fatalf("NewSecretName(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
            }
        })
    }
}
```

### Fyne Widget Testing

Use `fyne.io/fyne/v2/test` for headless GUI tests (no display required). Widget tests start from `test.NewTempApp`, which replaces the process-wide app, so they do not call `t.Parallel()`. The shared helpers are in `internal/ui/helpers_test.go`, and whole-app tests use the rig in `internal/ui/apprig_test.go`.

### Mocking Guidelines

- **Don't mock what you own.** Test your own code directly; mock only external boundaries.
- **Prefer dependency injection** over monkey patching. Pass collaborators as interface arguments to constructors.
- **Use fakes over mocks** when feasible: an in-memory implementation of an interface is better than a generated mock.
- Avoid `gomock` for most cases — a hand-written fake is clearer and more refactor-stable.

```go
// Illustrative fake store, not a mock (vlt's fakes, e.g. fakeClock, live in internal/ui/helpers_test.go)
type FakeStore struct {
    secrets map[string]*store.Secret
    Calls   []string
}

func (f *FakeStore) Get(_ context.Context, name string) (*store.Secret, error) {
    f.Calls = append(f.Calls, "Get:"+name)
    s, ok := f.secrets[name]
    if !ok {
        return nil, store.ErrSecretNotFound
    }
    return s, nil
}
```

## 4.3 Running Tests

```bash
# Fast feedback during development (stop at first failure)
go test -failfast ./...

# With race detector — always in CI
go test -race ./...

# Specific package or test function
go test ./internal/store/... -run TestStore_Get

# Full suite with coverage
go test -coverprofile=coverage.out ./...
go tool cover -html=coverage.out   # open in browser

# Run benchmarks (none exist yet; `make bench` runs the same)
go test -bench=. -benchmem ./internal/crypto/...

# Verbose output
go test -v ./...
```

---

# Stage 5: Verification & Quality Assurance

## 5.1 Static Analysis Pipeline

Run in this order (fastest to slowest):

```bash
# 1. Format check (instant; make fmt rewrites)
golangci-lint fmt --diff ./...

# 2. Vet (seconds)
go vet ./...

# 3. Lint (seconds)
golangci-lint run ./...

# 4. go.mod/go.sum tidy and verified; workflows and scripts linted
make mod-check workflow-lint

# 5. Tests with race detector, random order (seconds–minutes)
go test -race -shuffle=on -timeout 10m ./...

# 6. Vulnerability scan (seconds)
govulncheck ./...
```

Or simply: `make check`

## 5.2 Code Review Checklist

**Correctness**
- [ ] Does it handle all error paths? No `_ =` discarding a meaningful error.
- [ ] Are all edge cases handled? Empty slices, nil pointers, zero values.
- [ ] Are resources cleaned up? Files closed with `defer`, goroutines cancelled.
- [ ] Is there TOCTOU risk in filesystem operations?
- [ ] Does it handle context cancellation correctly?

**Types & Contracts**
- [ ] All exported functions and types have doc comments.
- [ ] Named types used for domain concepts (not raw `string`, `int` for IDs).
- [ ] Interfaces are small and defined at point of use.
- [ ] Error types are exported if callers need to inspect them.

**Security**
- [ ] No secrets or credentials hardcoded or in config files.
- [ ] User input is validated before use (path traversal, injection).
- [ ] Sensitive data is held in `memguard.LockedBuffer`, not plain `[]byte` or `string`.
- [ ] `memguard.LockedBuffer` is zeroed in all exit paths (defer Zero).
- [ ] No use of `math/rand` for security-sensitive random values — use `crypto/rand`.
- [ ] Subprocess calls use `exec.Command` with explicit args, never shell strings.

**Performance**
- [ ] No accidental O(n²) — linear searches on large collections use maps.
- [ ] No goroutine leaks — all goroutines have a termination path.
- [ ] `sync.Pool` used for frequently allocated temporary buffers.
- [ ] `strings.Builder` used for string concatenation in loops, not `+`.

**Maintainability**
- [ ] Functions are ≤40 lines (soft limit — split if exceeded without loss of clarity).
- [ ] Nesting depth ≤3 (use early returns to flatten).
- [ ] Names are descriptive and unambiguous. Avoid single-letter names outside short loops.
- [ ] No commented-out code.
- [ ] `t.Parallel()` in every new test except those that use fyne/test's app or change process state (HOME, PATH, env, a dependency's package variables) — see `internal/ui/helpers_test.go` and `internal/ui/style_test.go`.

## 5.3 CI Pipeline

The pipeline is `.github/workflows/ci.yml`; README.md's *Continuous integration* section describes it. Every action is pinned to a full commit SHA with a version comment, the workflow has `permissions: contents: read` (only `release` may write), checkout never persists credentials, tool versions are pinned in `env:`, and packaging jobs never use the Go cache. Jobs:

- **lint** — golangci-lint (pinned; also checks formatting) and `packaging/release-notes-test.sh`
- **workflow-lint** — actionlint (which shellchecks every `run:` block), zizmor (online audits, annotations only), shellcheck on `packaging/`
- **test** — matrix on ubuntu, macOS and Windows (`fail-fast: false`): `go vet`, `go test -race -shuffle=on -timeout 10m`; on Linux only, `go mod tidy -diff`, `go mod verify` and coverage. Tests that cannot run on an OS skip with `t.Skip(reason)`
- **vuln** — govulncheck (pinned), also weekly
- **build** — native cgo builds on Linux, macOS and Windows (Fyne cannot cross-compile with `CGO_ENABLED=0`)
- **package-macos**, **package-linux**, **release** — on pushes to `main` and `v*` tags, after the checks pass

Locally, `make check` runs the same checks.

## 5.4 Debugging

### Structured Approach

1. **Reproduce**: Write a failing test that demonstrates the bug before fixing anything.
2. **Isolate**: Narrow to the smallest input or state that triggers the issue.
3. **Diagnose**: Use Delve, slog output, or pprof to find the root cause.
4. **Fix**: Make the minimal change that fixes the root cause.
5. **Verify**: The failing test now passes. No other tests broke.
6. **Prevent**: Add the test to the suite permanently. Consider if a type or assertion could prevent recurrence.

---

# Stage 6: Build & Distribution

## 6.1 Versioning

Use [Semantic Versioning](https://semver.org/):

- **MAJOR**: Breaking API changes
- **MINOR**: New features, backward-compatible
- **PATCH**: Bug fixes, backward-compatible

Embed version at build time:

```go
// cmd/vlt/main.go
var version = "dev" // overridden by ldflags

// Makefile: LDFLAGS sets -X main.version=$(VERSION), from `git describe --tags --match 'v[0-9]*' --always --dirty` (or `dev`)
```

## 6.2 Changelog

Maintain `CHANGELOG.md` using [Keep a Changelog](https://keepachangelog.com/) format:

```markdown
## [Unreleased]

### Added
- Clipboard TTL countdown in status bar

### Fixed
- Auto-lock timer not resetting on keyboard events
```

## 6.3 Building & Packaging

`make build` builds for the host OS. Fyne needs cgo, so each OS builds natively (CI's `build` job). `make package-mac` (`packaging/macos/build-app.sh`) and `make package-linux` (`packaging/linux/build-appimage.sh`) make the release packages; there is no Windows package.

## 6.4 Release Checklist

Follow README.md → *Releasing*. v* tags are permanent (repository ruleset): never move a published release's tag; fix forward with the next patch. README's *If something goes wrong* covers reusing a number before the release is published.

---

# Quick Reference

## Best Practices Checklist

- [ ] `go mod tidy` run and `go.sum` committed
- [ ] `go test -race ./...` passes
- [ ] All exported symbols have doc comments
- [ ] Errors wrapped with `fmt.Errorf("context: %w", err)` at package boundaries
- [ ] Sentinel errors defined as `var Err* = errors.New(...)` (not `const`)
- [ ] No `_ =` discarding errors from meaningful operations
- [ ] `context.Context` passed as first arg to all blocking functions
- [ ] All goroutines have a documented termination path
- [ ] `defer resource.Close()` immediately after every resource acquisition
- [ ] `memguard.LockedBuffer` used for all passphrase/key material; `defer Zero()` in all paths
- [ ] `crypto/rand` used for all security-relevant random values
- [ ] `time.Now().UTC()` used everywhere — never bare `time.Now()`
- [ ] `slog` used for all logging — never `fmt.Println` in committed code
- [ ] `t.Parallel()` in every new test that doesn't use fyne/test's app or change process state
- [ ] Table-driven tests for functions with multiple input cases
- [ ] `golangci-lint` passes with no suppressions that aren't documented
- [ ] `govulncheck` passes in CI
- [ ] Fyne widget mutations only on main goroutine (use `fyne.Do()`)
- [ ] Build matrix CI covers Linux, macOS, Windows

