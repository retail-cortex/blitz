/**
 * Copyright 2026 Retail Cortex
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

// Proves SIFTA-05 and SIFTU-07: quote-aware /si argument tokenization and
// non-blocking background /si run execution with Studio monitor link.
import { create } from "@bufbuild/protobuf";
import { afterEach, describe, expect, it, vi } from "vitest";
import { SelfImproveCostSchema, SelfImproveRunSchema } from "./gen/blitz/v1/workspace_pb";

const startCalls: Array<Record<string, unknown>> = [];
let releaseTail: (() => void) | undefined;

vi.mock("./api", () => ({
  sessions: {
    getSessionSelfImprove: vi.fn(),
    setSessionSelfImprove: vi.fn(),
  },
  workspaces: {
    startSelfImprove: (req: Record<string, unknown>) => {
      startCalls.push(req);
      return (async function* () {
        yield {
          run: create(SelfImproveRunSchema, {
            runId: "si-bg-42",
            workspace: String(req.workspace ?? "/w"),
            target: String(req.target ?? "habits"),
            mode: String(req.mode ?? "code"),
            status: "running",
            active: true,
            background: Boolean(req.background),
            cost: create(SelfImproveCostSchema, { totalUsd: 0.05, maxCostUsd: 5 }),
          }),
          done: false,
        };
        await new Promise<void>((res) => {
          releaseTail = res;
        });
        yield {
          run: create(SelfImproveRunSchema, {
            runId: "si-bg-42",
            workspace: String(req.workspace ?? "/w"),
            target: String(req.target ?? "habits"),
            mode: String(req.mode ?? "code"),
            status: "completed",
            active: false,
            background: Boolean(req.background),
          }),
          done: true,
        };
      })();
    },
    listSelfImproveRuns: vi.fn(async () => ({ runs: [] })),
    watchSelfImproveRun: vi.fn(),
    stopSelfImprove: vi.fn(),
    recommendSelfImprove: vi.fn(),
    getSelfImproveDiff: vi.fn(),
    applySelfImproveNode: vi.fn(),
  },
}));

const { parseSIRunArgs, parseSIRunLine, rejoinQuotedTokens, runSICommand, tokenizeSIArgs } = await import("./siftCommands");
const { resetSiftRunsForTest } = await import("./siftRuns");

afterEach(() => {
  releaseTail?.();
  releaseTail = undefined;
  startCalls.length = 0;
  resetSiftRunsForTest();
});

describe("quote-aware /si parsing (SIFTA-05)", () => {
  it.each([
    {
      input: 'script:sql/check.py easy "ruff check ." eval "pytest -q tests/" budget 3',
      want: ["script:sql/check.py", "easy", "ruff check .", "eval", "pytest -q tests/", "budget", "3"],
    },
    {
      input: "code eval 'go test -count=1 ./pkg/...' easy 'go vet ./...'",
      want: ["code", "eval", "go test -count=1 ./pkg/...", "easy", "go vet ./..."],
    },
    {
      input: String.raw`code eval "python -c \"print(1)\""`,
      want: ["code", "eval", 'python -c "print(1)"'],
    },
    {
      input: String.raw`code eval echo\ hi`,
      want: ["code", "eval", "echo hi"],
    },
  ])("tokenizes $input", ({ input, want }) => {
    expect(tokenizeSIArgs(input)).toEqual(want);
  });

  it("rejects unclosed quotes and trailing backslashes (SIFTA-05)", () => {
    expect(tokenizeSIArgs('code eval "unterminated')).toBeUndefined();
    expect(tokenizeSIArgs("code eval 'unterminated")).toBeUndefined();
    expect(tokenizeSIArgs("code eval trailing\\")).toBeUndefined();
    expect(rejoinQuotedTokens(['"unclosed', "arg"])).toBeUndefined();
  });

  it("parses multi-word quoted eval and easy flags cleanly (SIFTA-05)", () => {
    const parsed = parseSIRunLine('script:sql/check.py easy "ruff check ." eval "pytest -q -k smoke" allow ".agents/skills/sql/scripts/check.py"');
    expect(parsed).toEqual({
      target: "script:sql/check.py",
      mode: "code",
      settings: {},
      allowPaths: [".agents/skills/sql/scripts/check.py"],
      easyCmd: "ruff check .",
      evalCmd: "pytest -q -k smoke",
    });

    const rejoined = parseSIRunArgs(["code", "easy", '"go', "vet", './..."', "eval", "'go", "test", "./...'"]);
    expect(rejoined).toMatchObject({ target: "code", mode: "code", easyCmd: "go vet ./...", evalCmd: "go test ./..." });
  });
});

describe("non-blocking /si run (SIFTA-05, SIFTU-07)", () => {
  it("launches background: true and returns immediately before stream completion with Studio monitor action", async () => {
    const said: Array<{ text: string; tone?: string }> = [];
    const snacks: Array<{ text: string; action?: { label: string; run: () => void } }> = [];
    const ctx = {
      dir: "/w",
      args: 'run script:sql/check.py easy "ruff check ." eval "pytest -q"',
      line: '/si run script:sql/check.py easy "ruff check ." eval "pytest -q"',
      sessionId: "s1",
      projectWaiting: 0,
      say: (text: string, tone?: "info" | "error") => said.push({ text, tone }),
      snack: (text: string, opts?: { action?: { label: string; run: () => void } }) => snacks.push({ text, action: opts?.action }),
      settingsChanged: vi.fn(),
    } as never;

    await runSICommand(ctx);

    // Returned immediately while the background stream tail is still pending!
    expect(releaseTail).toBeDefined();
    expect(startCalls).toHaveLength(1);
    expect(startCalls[0]).toMatchObject({
      workspace: "/w",
      target: "script:sql/check.py",
      mode: "code",
      easyCmd: "ruff check .",
      evalCmd: "pytest -q",
      background: true,
    });
    expect(said[0]?.text).toContain("si-bg-42");
    expect(snacks[0]?.text).toContain("si-bg-42");
    expect(snacks[0]?.action?.label).toBe("Open Self-Improve");
  });

  it("reports usage error on malformed quotes in /si run (SIFTA-05)", async () => {
    const said: Array<{ text: string; tone?: string }> = [];
    await runSICommand({
      dir: "/w",
      args: 'run code eval "unclosed',
      line: '/si run code eval "unclosed',
      sessionId: "s1",
      projectWaiting: 0,
      say: (text: string, tone?: "info" | "error") => said.push({ text, tone }),
      snack: vi.fn(),
    } as never);
    expect(said[0]?.tone).toBe("error");
    expect(startCalls).toHaveLength(0);
  });
});
