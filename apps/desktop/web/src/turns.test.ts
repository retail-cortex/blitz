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

import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import { TurnEventSchema, type TurnEvent } from "./gen/blitz/v1/turn_pb";
import { MessageSchema } from "./gen/blitz/v1/session_pb";
import { applyEvent, assignPromptIndices, failed, fromMessages, splitAttachments, withTools, groupTools, latestTurn, parseDiff, shouldRefreshUsage, summarizeArgs, tasksOf, turnAnswers, type Entry } from "./turns";

const text = (t: string, opts: { partial?: boolean; repeat?: boolean; thought?: boolean } = {}): TurnEvent =>
  create(TurnEventSchema, { author: "blitz", kind: { case: "text", value: { text: t, ...opts } } });
const call = (id: string, name: string, args = {}, partial = false): TurnEvent =>
  create(TurnEventSchema, { kind: { case: "toolCall", value: { id, name, args, partial } } });
const result = (id: string, name: string, res = {}): TurnEvent =>
  create(TurnEventSchema, { kind: { case: "toolResult", value: { id, name, result: res } } });
const finished = (message = ""): TurnEvent =>
  create(TurnEventSchema, {
    kind: { case: "finished", value: message ? { error: { reason: "RUN_FAILED", message } } : {} },
  });

const run = (events: TurnEvent[]) => events.reduce<Entry[]>(applyEvent, []);

describe("applyEvent", () => {
  it("puts an answer's sources under it (spec_056 CA-84)", () => {
    const cites = (url: string): TurnEvent => create(TurnEventSchema, { kind: { case: "citations", value: { items: [{ title: "Blitz", url, text: "" }] } } });
    const got = run([text("Blitz is an agent."), cites("https://a"), cites("https://b")]);
    expect(got).toEqual([
      {
        kind: "model",
        text: "Blitz is an agent.",
        author: "blitz",
        open: false,
        citations: [
          { title: "Blitz", url: "https://a", text: "" },
          { title: "Blitz", url: "https://b", text: "" },
        ],
      },
    ]);
    expect(run([cites("https://a")])).toEqual([]);
  });
  it("shows a notice as one, closing the answer before it", () => {
    const notice = (t: string, error: boolean): TurnEvent => create(TurnEventSchema, { kind: { case: "notice", value: { text: t, error } } });
    const got = run([text("Hel", { partial: true }), notice("Couldn't save this message", true), notice("Using the fallback model", false)]);
    expect(got).toEqual([
      { kind: "model", text: "Hel", author: "blitz", open: false },
      { kind: "notice", text: "Couldn't save this message", tone: "error" },
      { kind: "notice", text: "Using the fallback model", tone: "info" },
    ]);
  });
  it("shows streamed text once", () => {
    const got = run([text("Hel", { partial: true }), text("lo", { partial: true }), text("Hello", { repeat: true }), text(" again")]);
    expect(got).toEqual([
      { kind: "model", text: "Hello", author: "blitz", open: false },
      { kind: "model", text: " again", author: "blitz", open: false },
    ]);
  });

  it("keeps thoughts apart and leaves out streamed copies of tool calls", () => {
    const got = run([text("hmm", { thought: true }), call("1", "read_file", { path: "a" }, true), call("1", "read_file", { path: "a" })]);
    expect(got).toEqual([
      { kind: "thought", text: "hmm", open: false },
      { kind: "tool", id: "1", name: "read_file", args: { path: "a" } },
    ]);
  });

  it("matches results to their calls", () => {
    const got = run([call("1", "read_file"), call("2", "list_files"), result("1", "read_file", { content: "x" })]);
    expect(got[0]).toMatchObject({ id: "1", result: { content: "x" } });
    expect(got[1]).not.toHaveProperty("result");
  });

  it("ends a turn by closing open text and noting an error", () => {
    const got = run([text("partial", { partial: true }), finished("the run reached its cost limit")]);
    expect(got).toEqual([
      { kind: "model", text: "partial", author: "blitz", open: false },
      { kind: "notice", text: "the run reached its cost limit", tone: "error" },
    ]);
  });
});

describe("summaries", () => {
  it("summarizes arguments and spots failures", () => {
    expect(summarizeArgs({ path: "src/main.go" })).toBe("src/main.go");
    expect(summarizeArgs({ command: "x".repeat(100) })).toHaveLength(80);
    expect(failed({ error: "nope" })).toBe(true);
    expect(failed({ success: true })).toBe(false);
  });
});

const msg = (role: string, text: string, kind = "") => create(MessageSchema, { role, text, kind });

describe("thoughts and kinds", () => {
  it("collects streamed thinking once, apart from the answer", () => {
    const got = run([text("Let me ", { thought: true, partial: true }), text("look.", { thought: true, partial: true }), text("Let me look.", { thought: true }), text("Done")]);
    expect(got).toEqual([
      { kind: "thought", text: "Let me look.", open: false },
      { kind: "model", text: "Done", author: "blitz", open: false },
    ]);
  });

  it("adds a separator between runs to the answer, not as an entry", () => {
    const got = run([text("Plan approved."), text("\n\n"), text("done")]);
    expect(got.map((e) => ("text" in e ? e.text : ""))).toEqual(["Plan approved.\n\n", "done"]);
  });

  it("tells prompts from other user messages and numbers them", () => {
    const saved = [msg("user", "fix it"), msg("model", "ok"), msg("user", "also this", "steer"), msg("user", "(plan approved) go", "plan"), msg("user", "next")];
    const entries = fromMessages(saved);
    expect(entries.map((e) => (e.kind === "user" ? `${e.sub ?? "prompt"}:${e.index ?? "-"}` : e.kind))).toEqual(["prompt:0", "model", "steer:-", "plan:-", "prompt:4"]);
  });

  it("shows the images a saved prompt was sent with as named chips, not as text", () => {
    const [e] = fromMessages([msg("user", "What colours?\n[images: gradient.png, logo.jpg]")]);
    expect(e).toEqual({ kind: "user", text: "What colours?", index: 0, images: [{ url: "", name: "gradient.png" }, { url: "", name: "logo.jpg" }] });
    expect(splitAttachments("no images here")).toEqual({ text: "no images here" });
    expect(splitAttachments("a [images: inline] mention stays\nand more").images).toBeUndefined();
  });

  it("puts a reopened chat's tool calls back after their prompts, before the answers", () => {
    const entries = fromMessages([msg("user", "what's here?"), msg("model", "Nothing much."), msg("user", "read it"), msg("model", "Done.")]);
    const tools = [
      { turn: 0, prompt: "what's here?", call: { id: "a", name: "list_files", args: { path: "." } }, result: { result: { files: [] } } },
      { turn: 1, prompt: "read it", call: { id: "b", name: "read_file", args: { path: "x" } } },
      { turn: 5, prompt: "a prompt that isn't there", call: { id: "c", name: "grep" } },
    ];
    const out = withTools(entries, tools);
    expect(out.map((e) => (e.kind === "tool" ? `tool:${e.name}` : e.kind))).toEqual(["user", "tool:list_files", "model", "user", "tool:read_file", "model"]);
    expect(out[1]).toMatchObject({ kind: "tool", id: "a", result: { files: [] } });
    expect((out[4] as { result?: unknown }).result).toBeUndefined();
    // Matched by its prompt's text when the count is off (a prompt not saved as one).
    expect(withTools(entries, [{ turn: 0, prompt: "read it", call: { id: "d", name: "glob" } }]).map((e) => e.kind)).toEqual(["user", "model", "user", "tool", "model"]);
    expect(withTools(entries, [])).toBe(entries);
  });

  it("shows a background task that ended as a notice", () => {
    const entries = fromMessages([msg("user", "review it"), msg("model", "task-1 (qa) finished in 2m: all good", "task")]);
    expect(entries[1]).toEqual({ kind: "notice", text: "task-1 (qa) finished in 2m: all good", tone: "info" });
  });

  it("learns the index of prompts sent in this window", () => {
    const shown = [...fromMessages([msg("user", "a"), msg("model", "b")]), { kind: "user" as const, text: "c" }];
    const after = assignPromptIndices(shown, [msg("user", "a"), msg("model", "b"), msg("user", "c"), msg("model", "d")]);
    expect(after[2]).toMatchObject({ kind: "user", index: 2 });
    expect(assignPromptIndices(after, [msg("user", "a"), msg("model", "b"), msg("user", "c")])).toBe(after); // unchanged: same array
  });

  it("reads task lists from events", () => {
    const ev = create(TurnEventSchema, { kind: { case: "tasks", value: { items: [{ content: "x", status: "done" }] } } });
    expect(tasksOf(ev)?.[0].content).toBe("x");
    expect(tasksOf(text("hi"))).toBeUndefined();
  });
});

describe("parseDiff", () => {
  it("splits files and counts changes", () => {
    const d = "--- a/x.go\n+++ b/x.go\n@@ -1,2 +1,2 @@\n ctx\n-old\n+new\n+more\n--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1 @@\n+hi\n# big.bin: too large to diff\n";
    const files = parseDiff(d);
    expect(files.map((f) => `${f.path} +${f.added} -${f.removed}`)).toEqual(["x.go +2 -1", "new.txt +1 -0", "big.bin +0 -0"]);
    expect(files[0].lines.map((l) => l.kind)).toEqual(["hunk", "ctx", "del", "add", "add"]);
    expect(files[2].lines[0]).toEqual({ kind: "meta", text: "big.bin: too large to diff" });
    const deleted = parseDiff("--- a/gone.txt\n+++ /dev/null\n@@ -1 +0,0 @@\n-bye\n");
    expect(deleted[0].path).toBe("gone.txt");
  });
  it("reads git's headers: a summary, new, binary, renamed and deleted files", () => {
    const d = [
      " a.txt | 2 +-",
      " 1 file changed",
      "",
      "diff --git a/a.txt b/a.txt",
      "index 1111111..2222222 100644",
      "--- a/a.txt",
      "+++ b/a.txt",
      "@@ -1 +1 @@",
      "-one",
      "+two",
      "diff --git a/n.txt b/n.txt",
      "new file mode 100644",
      "index 0000000..3333333",
      "--- /dev/null",
      "+++ b/n.txt",
      "@@ -0,0 +1 @@",
      "+new",
      "diff --git a/logo.png b/logo.png",
      "new file mode 100644",
      "index 0000000..4444444",
      "Binary files /dev/null and b/logo.png differ",
      "diff --git a/old.txt b/moved.txt",
      "similarity index 100%",
      "rename from old.txt",
      "rename to moved.txt",
      "diff --git a/k.txt b/k.txt",
      "deleted file mode 100644",
      "index 5555555..0000000",
      "--- a/k.txt",
      "+++ /dev/null",
      "@@ -1 +0,0 @@",
      "-gone",
      "",
    ].join("\n");
    const files = parseDiff(d);
    expect(files.map((f) => `${f.path} +${f.added} -${f.removed}`)).toEqual(["a.txt +1 -1", "n.txt +1 -0", "logo.png +0 -0", "moved.txt +0 -0", "k.txt +0 -1"]);
    expect(files[1].lines.map((l) => l.kind)).toEqual(["hunk", "add"]);
    expect(files[2].lines).toEqual([{ kind: "meta", text: "Binary files /dev/null and b/logo.png differ" }]);
  });
});

describe("turnAnswers", () => {
  const user = (text: string, sub?: "steer" | "aside"): Entry => ({ kind: "user", text, sub });
  const model = (text: string): Entry => ({ kind: "model", text, author: "blitz", open: false });
  const tool: Entry = { kind: "tool", id: "1", name: "read_file" };
  it.each([
    { name: "one answer per turn needs no whole-turn copy", entries: [user("a"), model("x"), user("b"), model("y")], want: {} },
    {
      name: "a turn's parts, around tools and steering, joined",
      entries: [user("a"), model("first\n"), tool, user("more", "steer"), model("second"), model("  "), user("b"), model("z")],
      want: { 1: "first\n\nsecond", 4: "first\n\nsecond" },
    },
    { name: "an aside starts its own turn", entries: [user("a"), model("x"), user("q", "aside"), model("y")], want: {} },
  ])("$name", ({ entries, want }) => {
    expect(Object.fromEntries(turnAnswers(entries))).toEqual(want);
  });
});

describe("tool runs", () => {
  const user = (text: string, sub?: "steer" | "aside"): Entry => ({ kind: "user", text, sub });
  const model = (text: string): Entry => ({ kind: "model", text, author: "blitz", open: false });
  const tool = (id: string): Entry => ({ kind: "tool", id, name: "read_file" });
  const shape = (entries: Entry[]) => groupTools(entries).map((g) => (g.kind === "tools" ? `${g.at}:${g.tools.map((x) => x.id).join("+")}` : `${g.at}:${g.entry.kind}`));

  it.each([
    ["a lone call is a run", [user("go"), tool("a")], ["0:user", "1:a"]],
    ["calls in a row are one run", [user("go"), tool("a"), tool("b"), tool("c")], ["0:user", "1:a+b+c"]],
    ["text between calls splits runs", [tool("a"), model("so"), tool("b"), tool("c")], ["0:a", "1:model", "2:b+c"]],
  ])("%s", (_, entries, want) => {
    expect(shape(entries)).toEqual(want);
  });

  it("keeps a run's key as calls arrive, so it isn't redrawn", () => {
    const entries = [user("go"), tool("a")];
    const before = groupTools(entries)[1];
    entries.push(tool("b"));
    const after = groupTools(entries)[1];
    expect(before.kind).toBe("tools");
    expect(after.kind).toBe("tools");
    expect(after.at).toBe(before.at);
  });

  it.each([
    ["no prompt yet", [model("hi")], 0],
    ["the last prompt", [user("one"), model("a"), user("two"), tool("a")], 2],
    ["steering is part of the turn", [user("one"), tool("a"), user("faster", "steer"), tool("b")], 0],
    ["an aside starts one", [user("one"), user("why?", "aside")], 1],
  ])("the latest turn: %s", (_, entries, want) => {
    expect(latestTurn(entries)).toBe(want);
  });
});

describe("model files", () => {
  it("a file the model made is an entry of its own (spec_056 CA-71)", () => {
    const ev = create(TurnEventSchema, { author: "blitz", kind: { case: "modelFile", value: { uri: "blitz-image:abc", name: "gemini-3-pro-1a2b3c4d.png", mimeType: "image/png", path: "/x", size: 42n } } });
    const got = applyEvent([], ev);
    expect(got).toEqual([{ kind: "file", uri: "blitz-image:abc", name: "gemini-3-pro-1a2b3c4d.png", mime: "image/png", size: 42 }]);
  });
});

describe("shouldRefreshUsage (DSK-39a, DSK-78)", () => {
  it.each([
    ["non-partial tool call", call("1", "read_file", {}, false), true],
    ["partial tool call", call("1", "read_file", {}, true), false],
    ["tool result", result("1", "read_file"), true],
    ["approval request", create(TurnEventSchema, { kind: { case: "approvalRequest", value: { requestId: "r1", tool: "create_file" } } }), true],
    ["question", create(TurnEventSchema, { kind: { case: "question", value: { requestId: "q1", question: "Which?" } } }), true],
    ["non-partial text", text("Done.", { partial: false }), true],
    ["partial text", text("Do", { partial: true }), false],
    ["flow step", create(TurnEventSchema, { kind: { case: "flowStep", value: { workflow: "deploy", id: "s1", status: "running" } } }), true],
    ["tasks", create(TurnEventSchema, { kind: { case: "tasks", value: { items: [] } } }), false],
    ["finished", finished(), false],
  ] as const)("%s -> %s", (_, ev, want) => {
    expect(shouldRefreshUsage(ev)).toBe(want);
  });
});

