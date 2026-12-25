---
name: python
description: Write, test, refactor, and scaffold Python code and uv projects cleanly (asking layout first for new projects, modular modules, LSP/pyright AST navigation, Protocol-based testability, strict typing, DRY/KISS helper reuse, pytest parameterization/fixtures/hypothesis, ruff)
tags: [python, uv, pytest, packaging, project-setup, development]
version: "2.2.0"
author: "Blitz"
category: development
agents: [conductor, architect, sentinel, fabricator, arbiter]
trigger_phrases:
  - write this in python
  - change the python code
  - fix the python tests
  - add a python module
  - new python project
  - start a uv project
  - uv init
  - set up a python package
  - create a python library
  - python cli with uv
  - python monorepo with uv workspaces
execution_hints:
  hitl_tier: TIER_1_AUTO_READ
scripts:
  - name: audit
    description: Analyze Python files for monolithic modules, deep nesting, bare excepts, library print(), repeated long strings (DRY), and brute-force test branching
    language: builtin
    entry_point: python.audit
---
# Python Engineering & Testability

## 1. Look First (`lsp` AST & Project Environment)

- Read `pyproject.toml` (Python version floor, dependencies, `[tool.pytest.*]`, `[tool.ruff]`, `[tool.pyright]`/`[tool.mypy]`) and lockfiles (`uv.lock`, `poetry.lock`, `requirements*.txt`). Always execute inside the project's managed environment (`uv run`, `poetry run`, or documented venv); never `pip install` into system Python.
- **New Python or `uv` project:** never assume a flat layout — read `references/uv-project.md` (`read_skill_file`) first and ask which layout is needed (app, packaged app, library, single script, or workspace) before running `uv init`.
- **Navigate with `lsp` (`pyright`) and `graph_workspace` first:** use `lsp` `outline` to inspect classes, functions, and line ranges before reading large files; use `symbols`, `definition`, `references`, and `graph_workspace` to reuse existing utilities. Fall back to `search_workspace`/`grep` if `pyright` isn't available.
- Load progressive references via `read_skill_file`:
  - `references/architecture.md`: modular package structure, `Protocol`-based testability seams, modern typing, async/resource safety, and security rules.
  - `references/testing.md`: `pytest`, `@pytest.mark.parametrize`, fixtures/factories, `respx`/`httpx.MockTransport`, `pytest-asyncio`, `hypothesis`, and coverage.
  - `references/uv-project.md`: `uv` project layouts, workspaces, dependency management, and tool settings.

## 2. Design for Testability & Clean Architecture

- **Modular files & zero import-time side effects:** organize modules by cohesive domain responsibility (~300–450 lines max per file); never trigger network calls, disk writes, or env-dependent singleton instantiation at module import time so `pytest` collection stays fast and deterministic.
- **Explicit testability seams (`typing.Protocol` & DI):** separate pure domain transformations from I/O adapters; type external boundaries with narrow `typing.Protocol` interfaces and inject HTTP clients, repositories, clocks (`Callable[[], datetime]`), and config objects rather than reading globals or forcing tests into brittle `unittest.mock.patch` chains.
- **DRY, KISS & modern Python (3.11+):** reuse stdlib (`pathlib`, `dataclasses`, `functools`, `itertools`, `tomllib`, `enum.StrEnum`, `contextlib`) and existing project helpers; extract shared functions, constants, or package resource files instead of repeating call sequences or long inline strings/SQL.
- **Safe & typed Python:** annotate all public signatures (`list[str]`, `X | None`, `Sequence[T]`); use `dataclass(frozen=True, slots=True)` or Pydantic v2 models over untyped nested `dict`s; chain domain exceptions (`raise OrderError(...) from err`) and never use bare `except:`; manage all resources with `with` / `async with`; use `logging` over `print()` in library modules.

## 3. Test & Audit (`pytest`, Fixtures, Boundary Fakes, `hypothesis`)

- Author suites in `pytest` using plain `assert` introspection, `@pytest.mark.parametrize` (with `pytest.param(..., id=...)`), `pytest.raises(..., match=...)`, reusable factory fixtures in `conftest.py`, `tmp_path`, `monkeypatch`, boundary HTTP fakes (`respx` / `httpx.MockTransport` / `responses`), and `hypothesis` property tests for parsers/invariants — with zero `if`/`else` or `try`/`except` branching inside `test_*` functions. Read `references/testing.md`.
- Run `run_skill_script` (`skill: "python", script: "audit"`, optional `args: ["<dir>"]`) when authoring, reviewing, or refactoring Python code.

## 4. Check It (SDLC Gates)

Before calling work done:
1. Full test suite passes (`uv run pytest` or project runner, with `--cov` meeting the project's coverage floor).
2. Linter and formatter pass cleanly (`uv run ruff check` and `uv run ruff format --check`).
3. Static type checker (`pyright` / `mypy`) and `lsp` `diagnostics` report zero errors.
