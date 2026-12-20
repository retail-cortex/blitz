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
import { EvalFileSchema, EvalResultSchema, SkillInfoSchema } from "../gen/blitz/v1/workspace_pb";
import { agentsToRefine, evalNameFor, evalsForAgent, evalsForSkill, refineRequest, refineSkillRequest, skillsToRefine, uncoveredSkills } from "./evalCoverage";

describe("eval coverage (SKEV-04, SKEV-05, SKEV-07)", () => {
  const evals = [create(EvalFileSchema, { name: "a", agents: ["support"], skills: ["tone"] }), create(EvalFileSchema, { name: "b", agents: ["qa", "support"] }), create(EvalFileSchema, { name: "c" })];

  it("finds the evals of an agent or a skill", () => {
    expect(evalsForAgent(evals, "support").map((e) => e.name)).toEqual(["a", "b"]);
    expect(evalsForAgent(evals, "nobody")).toEqual([]);
    expect(evalsForSkill(evals, "tone").map((e) => e.name)).toEqual(["a"]);
  });

  it("identifies skills without covering evals or scenarios (SKEV-04, SKEV-05)", () => {
    const skills = [
      create(SkillInfoSchema, { name: "tone", project: true, scenarios: 0 }),
      create(SkillInfoSchema, { name: "sql", project: true, scenarios: 2 }),
      create(SkillInfoSchema, { name: "uncovered-proj", project: true, scenarios: 0 }),
      create(SkillInfoSchema, { name: "builtin-only", project: false, scenarios: 0 }),
    ];
    expect(uncoveredSkills(skills, evals)).toEqual(["uncovered-proj"]);
    expect(uncoveredSkills(skills, evals, true)).toEqual(["uncovered-proj", "builtin-only"]);
  });

  it("names an agent's first eval", () => {
    expect(evalNameFor("support", ["qa"])).toBe("support");
    expect(evalNameFor("support", ["support"])).toBe("support-evals");
    expect(evalNameFor("support", ["support", "support-evals"])).toBe("support-evals-2");
  });

  it("asks to refine agents and skills from missed cases (SKEV-07)", () => {
    const r = (agent: string, status: string, extra = {}) => create(EvalResultSchema, { agent, status, prompt: "How long?", expected: "30 days", output: "Whenever", ...extra });
    const results = [
      r("support", "pass", { skillsUsed: ["tone"] }),
      r("support", "warn", { reason: "No number.", skillsUsed: ["tone"] }),
      r("qa", "error"),
      r("qa", "fail", { output: "", skillsUsed: ["sql"] }),
    ];
    expect(agentsToRefine(results)).toEqual(["support", "qa"]);
    expect(skillsToRefine(results, ["explicit-skill"])).toEqual(["explicit-skill", "tone", "sql"]);
    expect(skillsToRefine([r("support", "pass")], ["tone"])).toEqual([]);
    expect(skillsToRefine([r("support", "error")], ["tone"])).toEqual([]);

    const ask = refineRequest(results, "support");
    expect(ask).toContain("- Prompt: How long?\n  Expected: 30 days\n  It answered: Whenever\n  Why: No number.");
    expect(ask.match(/- Prompt/g)).toHaveLength(1);
    expect(refineRequest(results, "qa")).toContain("It answered: (nothing)");
    expect(refineRequest([r("x", "error")], "x")).toBe("");

    const skillAsk = refineSkillRequest(results, "tone");
    expect(skillAsk).toContain('skill "tone"');
    expect(skillAsk).toContain("Skills used: tone");
    expect(refineSkillRequest([r("x", "pass")], "tone")).toBe("");
  });
});
