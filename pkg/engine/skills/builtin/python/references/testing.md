# Python Testing, `pytest` Ecosystem & Verification Best Practices

## 1. Core Stack (`pytest` + Plugins)

- **Runner & assertions:** `pytest` with plain `assert` (rich AST value-diff introspection), `pytest.approx` for floating-point comparisons, and `pytest.raises(ExcType, match=r"...")` for error contracts — never `unittest.TestCase` `self.assertEqual` ceremony in new code.
- **Recommended `pyproject.toml` baseline:**

  ```toml
  [tool.pytest.ini_options]
  testpaths = ["tests"]
  addopts = ["--strict-markers", "--strict-config", "-ra"]
  xfail_strict = true
  ```

- **Standard companion libraries:**
  - `pytest-cov`: line and branch coverage (`pytest --cov=src --cov-branch --cov-fail-under=90`).
  - `pytest-asyncio` (or `anyio` plugin): testing `async def` coroutines and `AsyncClient` flows (`asyncio_mode = "auto"` or `@pytest.mark.anyio`).
  - `respx` (for `httpx`) / `responses` (for `requests`) / `httpx.MockTransport`: deterministic HTTP boundary interception.
  - `hypothesis`: property-based and stateful testing for parsers, codecs, math, and state machines.
  - `time-machine` (or injected clock functions): fast, low-overhead UTC time travel without sleeping.
  - `pytest-xdist` (`pytest -n auto`): parallel test execution that exposes hidden shared global/file state.

## 2. Declarative Parameterization (Zero Brute-Force Branching)

- Drive input/output matrices with `@pytest.mark.parametrize` and descriptive `pytest.param(..., id="...")` labels so failure reports pinpoint the exact case.
- **Never put `if`/`else` or `try`/`except` inside `test_*` functions:**
  - When mixing valid cases and expected exceptions in one table, pair inputs with `contextlib.nullcontext(expected)` and `pytest.raises(ValueError, match="...")`:

    ```python
    from contextlib import nullcontext as does_not_raise
    import pytest

    @pytest.mark.parametrize(
        ("raw", "expectation"),
        [
            pytest.param("42", does_not_raise(42), id="valid-positive"),
            pytest.param("0", does_not_raise(0), id="valid-zero"),
            pytest.param("-1", pytest.raises(ValueError, match="non-negative"), id="negative-rejected"),
        ],
    )
    def test_parse_quantity(raw: str, expectation) -> None:
        with expectation as expected:
            got = parse_quantity(raw)
            if expected is not None:
                assert got == expected
    ```

  - Better yet, keep happy-path value tables and invalid-input `pytest.raises` tables in **two separate `@pytest.mark.parametrize` functions** (`test_parse_quantity_valid` and `test_parse_quantity_invalid`) so neither function contains a single `if` statement (passing `python.audit` `test-branching` cleanly).

## 3. Fixtures, Factory Helpers & Boundary Fakes

- **Factory-as-fixture over rigid deep fixture chains:** expose small builder fixtures in `tests/conftest.py` (`make_order(**overrides)`) so each test specifies only the fields relevant to the invariant under test.
- **Hermetic built-in fixtures:**
  - `tmp_path`: isolated `pathlib.Path` temp directory per test (never hardcode `/tmp`).
  - `monkeypatch`: scoped `setenv`, `delenv`, `setattr`, and `chdir` automatically undone on teardown.
  - `caplog` (`caplog.at_level(logging.WARNING)`) and `capsys`: verify structured log messages and CLI stdout/stderr cleanly.
- **Boundary fakes over `unittest.mock.patch`:**
  - Patching private module imports (`@patch("pkg.service._fetch_user")`) couples tests to internal call graphs and silently passes when signatures drift.
  - Instead, inject an in-memory fake satisfying the consumer's `Protocol` (or use `httpx.MockTransport` / `respx.mock` / in-memory SQLite `:memory:` at the outer I/O edge). If `unittest.mock.create_autospec(..., spec_set=True)` is unavoidable for a third-party SDK, always enforce `spec_set=True`.

## 4. Property-Based Testing (`hypothesis`) & Edge Cases

- Pair concrete boundary examples with `@given(...)` property tests for serialization round-trips (`decode(encode(x)) == x`), idempotency (`normalize(normalize(s)) == normalize(s)`), sort/merge invariants, and parser fuzzing:

  ```python
  from hypothesis import given, strategies as st

  @given(st.text())
  def test_slugify_is_idempotent_and_ascii(raw: str) -> None:
      slug = slugify(raw)
      assert slugify(slug) == slug
      assert slug.isascii()
  ```

- Always cover empty collections, `None` vs `0` vs `""` falsy traps, Unicode normalization/surrogates, timezone-aware vs naive `datetime` boundaries, and cancellation/timeout error paths.
