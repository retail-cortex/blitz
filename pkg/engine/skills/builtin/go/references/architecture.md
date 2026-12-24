# Go Architecture, Enterprise Project Layout & Best Practices

## Enterprise Go Project Layout (`golang-standards/project-layout`)

For multi-team services, CLIs, and enterprise repositories, follow the Standard Go Project Layout (keep only the directories the project actually uses; never create empty boilerplate folders, and **never** use a top-level `/src` directory):

```text
enterprise-app/
├── go.mod
├── go.sum
├── cmd/                     # Main applications; dir name == binary name
│   └── myapp/
│       └── main.go          # Thin entrypoint: flags/config, DI wiring, signal handling
├── internal/                # Compiler-enforced private application & library code
│   ├── app/
│   │   └── myapp/           # Application-specific logic (handlers, services, domain)
│   └── pkg/                 # Private libraries shared across internal apps
├── pkg/                     # Public library code safe for external modules to import
├── api/                     # OpenAPI/Swagger specs, JSON schemas, proto definitions
├── web/                     # Static web assets, server-side templates, SPAs
├── configs/                 # Config file templates or default configs
├── init/                    # Systemd, upstart, runit, supervisord configs
├── scripts/                 # Build, install, analysis scripts (keeps Makefile small)
├── build/
│   ├── package/             # Dockerfiles, cloud/AMI, deb/rpm/pkg packaging
│   └── ci/                  # CI pipeline configs & helper scripts
├── deployments/             # Kubernetes/Helm, Terraform, docker-compose (or deploy/)
├── test/                    # External integration/e2e test apps & test/data (or test/testdata)
├── docs/                    # Design and user documentation (beyond godoc)
├── tools/                   # Supporting dev/build tools (may import pkg/ and internal/)
├── examples/                # Runnable examples for apps and public libraries
├── third_party/             # External helper tools, forked code, Swagger UI
├── githooks/                # Git hook scripts
├── assets/                  # Logos, images, repo assets
└── .golangci.yml            # Linter configuration
```

### Directory Rules

- **`/cmd`:** Match each subdirectory to the executable name (`cmd/apiserver/main.go`, `cmd/worker/main.go`). Keep `main()` minimal: parse flags/env, wire dependencies, handle `signal.NotifyContext`, and invoke `internal/` or `pkg/`.
- **`/internal`:** Default home for all non-public code. Optionally split into `internal/app/<app>` and `internal/pkg/<shared>` in multi-binary repos.
- **`/pkg`:** Only for packages intended and safe for external projects to import; treat its exported surface as a versioned API contract.
- **`/vendor`:** Optional (`go mod vendor`); do not commit `vendor/` for libraries.
- **`/src`:** Never create a top-level `/src` directory in Go projects.

## Package & File Organization Rules

- **One package per directory**, named by what it provides (`invoice`, `auth`, `retry` — never `utils`, `common`, `helpers`, or `models`).
- **Keep `main.go` thin:** parse flags/config, construct dependencies, wire signal context (`signal.NotifyContext`), run, and exit. Business logic belongs in `internal/`.
- **Keep files focused (~300–500 lines):** split large packages along cohesive boundaries (e.g., `store.go`, `validate.go`, `render.go`, `errors.go`) instead of accumulating a monolithic file.
- **No `init()` side effects or package-level mutable state:** inject dependencies via structs or parameters so tests run safely in parallel (`t.Parallel()`).
- **Avoid import cycles:** keep dependency direction strictly acyclic (domain types at the bottom, adapters/handlers above).

## Naming, Documentation & Modern Idioms

- **Effective Go naming:**
  - Exported identifiers and packages have doc comments starting with the symbol name (`// NewClient creates...`).
  - Omit `Get` on getters (`u.Name()`, not `u.GetName()`).
  - Name single-method interfaces with `-er` (`Reader`, `Validator`, `Store`).
  - Keep initialisms consistent (`userID`, `httpClient`, `URL`, not `userId` or `Url`).
- **Modern stdlib (Go 1.22+):** prefer `slices`, `maps`, `cmp.Or`, `errors.Join`, `log/slog` for structured logging, `sync.OnceFunc`/`OnceValue`, `os.Root` for directory-confined file access, and `http.ServeMux` method/path patterns (`"GET /items/{id}"`).

## Designing for Testability (Ports, Seams & Pure Cores)

- **Functional core, imperative shell:** keep parsing, validation, state transitions, and policy evaluation as pure functions taking values and returning `(Result, error)` so 80%+ of domain edge cases test in microseconds without I/O.
- **Consumer-owned narrow interfaces:** declare 1–3 method interfaces next to the caller (`type TokenVerifier interface { Verify(ctx context.Context, tok string) (Claims, error) }`). Never export giant 15-method "service interfaces" next to the concrete implementation just for mocking.
- **Stream & `fs.FS` boundaries over raw file paths:** accept `io.Reader`, `io.Writer`, or `fs.FS` in parsers and loaders (wrapping `os.Open` / `os.DirFS` in a thin outer helper) so unit tests pass `strings.NewReader` or `fstest.MapFS` without touching disk.
- **Deterministic seams for time, randomness, and backoff:** inject `now func() time.Time` (defaulting to `time.Now` when `nil`) and jitter/sleep hooks on structs so retry, expiry, and circuit-breaker logic can be tested deterministically without real sleeps.

## Complexity, DRY & KISS

- **Flat control flow:** keep functions short (~40–80 lines) and cyclomatic complexity low (<= 10–12). Use guard clauses and early returns rather than nested `if`/`else` pyramids.
- **Reuse before writing:** run `lsp` `symbols` or `search_workspace` before introducing a helper, parser, or client wrapper.
- **Extract shared helpers & constants:** when a multi-step call sequence, validation, or long-form string/query/prompt repeats (or approaches 3+ uses), extract a small helper function, constant, or `//go:embed` template file. Don't over-abstract a one-off into unnecessary generics or interface hierarchies.

## Errors, Interfaces, Context, Concurrency & Security

- **Errors:** wrap with context (`fmt.Errorf("reading %s: %w", path, err)`), inspect with `errors.Is`/`errors.As`, and expose sentinel errors (`var ErrNotFound = errors.New(...)`) when callers branch on them. Handle each error once (log or return, never both).
- **Interfaces:** small (1–3 methods), defined in the consuming package, not alongside the implementation. Accept interfaces, return concrete structs.
- **Context:** `ctx context.Context` is the first parameter of I/O or blocking functions, never stored in structs, and checked via `select` on `ctx.Done()` in loops. Always `defer cancel()` for `context.WithTimeout`/`WithCancel`.
- **Concurrency & resources:** every goroutine has an owner (`sync.WaitGroup`, `errgroup.Group`) and shutdown path. Place `sync.Mutex` directly above the fields it protects. `defer f.Close()` immediately after opening; check errors on `Close()` for writers.
- **Security hygiene:** never use `http.DefaultClient` (set explicit `Timeout` and `Dialer` timeouts); bound `io.ReadAll` with `io.LimitReader`; sanitize/confine file paths (`filepath.Clean` + prefix check or `os.Root`); never build SQL/shell strings via `fmt.Sprintf`.
