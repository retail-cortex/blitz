# Go Testing, Frameworks & Verification Best Practices

## 1. Frameworks & Assertion Libraries

- **Standard `testing` foundation:** every suite runs through `go test` (`*testing.T`, `*testing.B`, `*testing.F`, `testing.TB`) so `bazel test --config=race`, IDE runners, `-run`, `-count=1`, and `-coverprofile` work uniformly without custom runners.
- **`github.com/stretchr/testify` (`require` + `assert`):**
  - Use `require` (`require.NoError(t, err)`, `require.NotNil(t, got)`, `require.Len(t, items, 2)`) for **fatal preconditions** that would panic or make subsequent assertions meaningless.
  - Use `assert` (`assert.Equal`, `assert.ErrorIs`, `assert.ErrorContains`, `assert.ElementsMatch`, `assert.EventuallyWithT`) for independent checks within the same subtest so a single failure still reports sibling mismatches.
- **`github.com/google/go-cmp/cmp`:** use `cmp.Diff(want, got, opts...)` (with `cmpopts.IgnoreFields`, `cmpopts.EquateEmpty`, `cmpopts.EquateErrors`, or `protocmp.Transform()` for protobufs) when comparing deep structs where pinpointing the exact field delta matters.
- **Standard test doubles in stdlib:**
  - `net/http/httptest`: `httptest.NewServer` / `httptest.NewTLSServer` for outbound HTTP clients; `httptest.NewRequest` + `httptest.NewRecorder` for handlers and middleware.
  - `testing/fstest`: `fstest.MapFS` for fast, hermetic filesystem and `//go:embed` bundle tests.
  - `testing/iotest`: `iotest.ErrReader`, `iotest.OneByteReader`, and `iotest.HalfReader` to prove streaming code handles short reads and mid-stream I/O failures.
  - `net.Pipe()`: full-duplex in-memory `net.Conn` pairs for framing, RPC, and timeout tests without binding ephemeral TCP ports.

## 2. Declarative Table-Driven Tests (Zero Brute-Force Branching)

- Group related scenarios in `cases := []struct{ name string; ... }{ ... }` (or `map[string]struct{ ... }` so Go's randomized map iteration catches hidden order dependencies) and execute each with `t.Run(tc.name, func(t *testing.T) { ... })`.
- **Never put `if`/`else` trees inside the loop body:**
  - Encode expected outcomes declaratively on the row: `want Result`, `wantErr string` (or `wantErrIs error`), and optional `check func(t *testing.T, got Result)` callbacks:

    ```go
    for _, tc := range cases {
    	t.Run(tc.name, func(t *testing.T) {
    		got, err := ParseConfig(tc.input)
    		if tc.wantErr != "" {
    			require.ErrorContains(t, err, tc.wantErr)
    			return
    		}
    		require.NoError(t, err)
    		assert.Equal(t, tc.want, got)
    	})
    }
    ```

  - Notice the single early-return error guard (`if tc.wantErr != "" { ...; return }`) has **no `else` branch** and keeps the happy path flat (passing `go.audit`'s `test-branching-in-loop` check). In stdlib-only modules (where `go.mod` does not depend on `testify`), use the exact same early-return pattern with `t.Fatalf` / `t.Errorf` rather than adding third-party dependencies unasked.
  - When two scenarios require fundamentally different setup topologies or lifecycle sequences, write two focused `Test<Behavior>` functions instead of cramming boolean mode flags into one table.

## 3. Boundary Fakes Over Fragile Internal Mocks

- Prefer small, hand-written in-memory **fakes** or **functional stubs** implementing the consumer's 1–3 method interface:

  ```go
  type fakeStore struct {
  	mu    sync.Mutex
  	items map[string]Item
  	err   error
  }
  ```

- Avoid reflection-heavy mock call-order expectations (`EXPECT().Foo().Times(1)`) on internal collaborators — they break on harmless refactors while missing real state bugs. Verify **observable state, returned values, emitted events, and persisted side effects** instead.

## 4. Helpers, Hermetic Isolation & Parallelism

- **Always call `t.Helper()`** as the first line of every test helper, fixture builder, or custom assertion accepting `*testing.T` or `testing.TB` so failure stack traces point to the caller.
- **Hermetic lifecycle hooks:**
  - `t.TempDir()` for scratch directories (auto-removed after the test).
  - `t.Setenv("KEY", "val")` for environment overrides (note: incompatible with `t.Parallel()` in the same test).
  - `t.Cleanup(func() { ... })` registered right inside fixture constructors (`newTestServer(t)`) so callers cannot forget teardown.
- **Parallel safety:** mark pure/isolated tests and subtests `t.Parallel()` to surface shared-state bugs early and cut suite wall time.

## 5. Concurrency, Race Detection & Leak Prevention

- **Always run `-race`** (`go test -race ./...` or `bazel test --config=race //...`). Write concurrent stress subtests that spawn `N` goroutines reading/writing through a shared registry, cache, or session manager behind a `start := make(chan struct{})` barrier (`close(start)` releases all workers simultaneously).
- **Zero arbitrary `time.Sleep` Synchronization:** coordinate goroutines in tests with channels, `sync.WaitGroup`, deterministic clock hooks, or `require.EventuallyWithT(t, func(collect *assert.CollectT) { ... }, 2*time.Second, 10*time.Millisecond)` — never fixed `time.Sleep(100 * time.Millisecond)` guesses that flake on loaded CI runners.
- **Goroutine & Context Hygiene:** test `ctx` cancellation and deadline expiry explicitly; verify background workers exit before `t.Cleanup` completes (using `go.uber.org/goleak` where adopted or explicit `Close()` / `Wait()` drains).

## 6. Fuzzing, Golden Files & Benchmarks

- **Native Fuzzing (`*testing.F`):** add `func Fuzz<Target>(f *testing.F)` for parsers, tokenizers, frontmatter splitters, path sanitizers, wire codecs, and query builders. Seed `f.Add(...)` with boundary corpora (empty, UTF-8, NUL bytes, nested delimiters) and assert round-trip or panic-free invariants (`go test -fuzz=FuzzParse -fuzztime=30s`).
- **Golden Files (`testdata/`):** store multi-line rendered outputs or complex fixtures under `testdata/` (which the Go toolchain ignores during package builds) and gate regeneration behind a `var update = flag.Bool("update", false, "update golden files")` flag.
- **Allocation-Aware Benchmarks (`*testing.B`):** call `b.ReportAllocs()`, reset setup cost (`b.ResetTimer()`), and compare before/after throughput and `allocs/op` with `benchstat`.
