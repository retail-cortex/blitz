# Python Architecture, Testability & Modern Idioms

## 1. Module Decomposition & Import Hygiene

- **Cohesive domain modules (~300–450 lines ceiling):** split HTTP/CLI entrypoints, pure domain models/rules, persistence repositories, and outbound API clients into focused modules. Promote multi-file domains to subpackages with an explicit `__all__` surface in `__init__.py`.
- **Zero import-time I/O or global mutation:** never connect to databases, read environment files, configure root loggers, or start background threads at module top level. Construct runtime state inside an explicit `create_app(settings)` / `main()` factory gated behind `if __name__ == "__main__":` or `[project.scripts]`.

## 2. Designing for Testability (`Protocol`, Pure Cores & Dependency Injection)

- **Pure core, imperative shell:** keep business calculations, validation, parsing, and state transitions pure (immutable inputs -> typed return values) so unit tests exercise edge cases directly without mocks or I/O.
- **Structural ports with `typing.Protocol`:** define narrow consumer-side protocols (1–3 methods) instead of deep inheritance trees:

  ```python
  from typing import Protocol

  class LedgerReader(Protocol):
      def balance_cents(self, account_id: str) -> int: ...
  ```

  Production code passes the real database adapter; tests pass a 10-line in-memory `FakeLedger` class without `unittest.mock.MagicMock` or monkeypatching private imports.
- **Injectable non-determinism:** pass `now: Callable[[], datetime] = lambda: datetime.now(UTC)`, `rng` / ID generators, and `httpx.Client` / `httpx.AsyncClient` instances into services rather than calling `datetime.now()` or creating ad-hoc HTTP sessions inside domain methods.

## 3. Complexity, DRY & KISS

- **Flat control flow:** use guard clauses and early returns to keep indentation <= 3–4 levels and functions concise (~40–70 lines).
- **Extract shared logic & static templates:** search existing helpers (`lsp` `symbols` / `search_workspace`) before writing new ones. Move repeated multi-step pipelines into named helpers and long inline SQL/prompts/schemas into constants or `importlib.resources` files.
- **Idiomatic stdlib constructs:** prefer `pathlib.Path` over `os.path`, `@dataclass(frozen=True, slots=True)` (or Pydantic `BaseModel` at untrusted external boundaries) over raw `dict[str, Any]`, comprehensions/generators over `map`/`filter` lambdas, and `enum.StrEnum` over magic string constants.

## 4. Typing, Errors, Async & Security Hygiene

- **Strict annotations:** type every public parameter and return value (`Sequence[Item]`, `Mapping[str, int]`, `T | None`, `TypeAlias` / `type` statements). Narrow `Any`/`object` payloads at external boundaries with Pydantic/TypedDict validation or `TypeGuard`.
- **Exception discipline:** define a package-level base exception (`class BillingError(Exception): pass`) for recoverable domain errors; catch specific exception classes only (never bare `except:`); preserve tracebacks with `raise BillingError("...") from err`.
- **Async & resource lifecycles:** manage files, locks, sockets, and HTTP clients with `with` / `async with` (`contextlib.ExitStack` / `AsyncExitStack` for dynamic resources). Use `asyncio.TaskGroup` (Python 3.11+) for structured concurrency so sibling tasks cancel cleanly on failure, and never invoke blocking sync I/O (`requests`, `time.sleep`, sync file/DB drivers) inside `async def`.
- **Security boundaries:** pass argument lists to `subprocess.run([...], shell=False, check=True, timeout=...)` (never `shell=True` with user input); use `yaml.safe_load` / parameterized SQL; resolve and confine user-supplied file paths (`path.resolve().is_relative_to(base_dir)`).
