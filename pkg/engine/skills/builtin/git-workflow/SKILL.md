---
name: git-workflow
description: Conventional commits, specification traceability, pre-commit verification gates, safe branching/worktrees, and pull request workflows
tags: [git, workflow, commits, pr, devops]
version: "1.2.0"
author: "Blitz"
category: workflow
trigger_phrases:
  - commit these changes
  - create a pull request
  - git branch workflow
  - clean up git history
  - stage and push commits
---
# Git Workflow, Atomic Checkpoints & Pull Requests

## 1. Pre-Commit Verification & Hygiene

- **Inspect before staging:** run `git status` and `git diff` (plus `git diff --staged`) to review every modified hunk.
- **Run repository gates first:** execute the workspace's formatter, linter, dependency/build checks, and affected test targets (e.g., `.agents/scripts/preflight.sh` and race/coverage tests when present) before creating a commit.
- **Protect secrets & scratch files:** stage explicit paths (`git add <paths>`) rather than blind `git add -A` when untracked files exist. Never stage `.env*` secrets, credentials, OS keychain exports, build artifacts, or `.agents/scratch/` working files.

## 2. Atomic Commits & Conventional Commit Format

Keep each commit focused on one cohesive logical change that compiles and passes tests on its own:

- `feat(<scope>): <imperative summary>` — new user-facing or API capability
- `fix(<scope>): <imperative summary>` — bug fix (paired with a regression test)
- `refactor(<scope>): <imperative summary>` — behavior-preserving structural improvement
- `perf(<scope>): <imperative summary>` — measured performance or memory optimization
- `test(<scope>): <imperative summary>` — adding or strengthening tests
- `docs(<scope>): <imperative summary>` — documentation, specs, or release notes
- `build(<scope>):` / `ci(<scope>):` / `chore(<scope>):` — toolchain, CI, or maintenance
- `checkpoint: <summary>` — intermediate local WIP checkpoint on a feature branch

**Specification traceability:** when implementing requirements from `.agents/specs/` (IDs such as `AUTH-01`), include `Implements: AUTH-01` in the commit body/footer so `blitz spec verify` traces the commit directly to the specification.

## 3. Safe Branching, History & Worktree Discipline

- Never force-push (`git push -f` / `--force`), run `git reset --hard` on uncommitted user changes, or rewrite published branch history unless the user explicitly asks for a feature-branch rebase (`--force-with-lease`).
- Prefer isolated git worktrees for parallel experiments or background tasks so the user's active checkout stays clean.

## 4. Push & Pull Request Flow (Repo-Agnostic)

- **Push:** run `git push -u origin <branch>` (or `git push` when upstream is already tracked).
  - **SSH sandbox fallback (GitHub):** if `git push` fails with `Permission denied (publickey)` or a `known_hosts` sandbox error on a `git@github.com:...` remote while `gh auth status` is authenticated, push over HTTPS using `gh` credentials without mutating `origin`:
    1. Derive the HTTPS URL from `git remote get-url origin` (`git@github.com:org/repo.git` -> `https://github.com/org/repo.git`).
    2. Run `git -c credential.helper='!gh auth git-credential' push -u <https-url> HEAD:<branch>`.
- **Pull Request:** inspect `git log <base>..HEAD` so the PR covers **every** commit on the branch (not just the latest), check `gh pr view` first in case a PR already exists, and create with `gh pr create --title "<conventional title>" --body "..."` containing:
  - **Summary**: concise bullets explaining *what* changed and *why*
  - **Specification / Issue Links**: `Implements: <ID>` or `Closes #<num>` when applicable
  - **Verification**: exact build, lint, audit, and test/coverage commands executed.
