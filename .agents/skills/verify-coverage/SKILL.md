---
name: verify-coverage
description: Runs the local test suite with race detection and verifies that test coverage meets or exceeds the required 94% floor
---

# Verify Coverage

Runs project Go unit and integration tests under the race detector, aggregates coverage metrics, and ensures coverage satisfies the 94% floor.

## When to Use

- Before submitting changes to Go code in the monorepo.
- When verifying test coverage floors or debugging race conditions and test failures.
- When instructed by CI or pre-commit checks.

## Prerequisites (macOS)

Integration tests that depend on containers require a running Docker daemon:

1. Check Colima status:
   ```bash
   colima status
   ```
2. Start Colima if not running:
   ```bash
   colima start --cpu 4 --memory 8
   ```
3. Verify Docker socket availability:
   ```bash
   docker info
   ```

## Procedure

1. **Run full coverage suite**:
   Execute the project verification script:
   ```bash
   .agents/scripts/test-coverage.sh
   ```

2. **Run targeted tests during debugging**:
   When fixing a specific package or test failure:
   ```bash
   bazel test --config=race //pkg/engine/...
   bazel test --config=race //pkg/engine:engine_test --test_filter=TestSpecificCase
   ```

3. **Inspect coverage deficits and failures**:
   - Check overall line coverage against the floor in `tools/coverage/floor.txt`.
   - Inspect generated reports in `docs/data/coverage.json` or run `tools/coverage.sh --keep_going` to identify uncovered lines and error branches.
   - For race conditions, review the Bazel test log paths emitted in the test failure output.

4. **Remediate coverage gaps**:
   - Add table-driven Testify unit tests for uncovered branches and edge cases.
   - Ensure mock or stub coverage does not mask real error paths.

5. **Re-verify**:
   Re-run `.agents/scripts/test-coverage.sh` and ensure it exits with code 0.

## Conventions

- Use table-driven tests (`testify/assert`, `testify/require`).
- Do not lower the 94% threshold in `tools/coverage/floor.txt` without explicit approval.
- Do not disable race detection (`--config=race`) to bypass flaky data races.

## Hand Back

- Final coverage percentage achieved versus the required floor.
- Confirmation that race detection passed without warnings.
- List of packages modified or tests added to close coverage deficits.
