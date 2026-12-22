// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/retail-cortex/blitz/pkg/engine/session"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	"github.com/retail-cortex/blitz/pkg/observability"
)

// skillMentionRE is \skill-name where a word starts (spec_013_skills
// SK-104): a backslash, then a skill's name.
var skillMentionRE = regexp.MustCompile(`(?:^|[\s(\[{"'])\\([a-z0-9]+(?:-[a-z0-9]+)*)`)

// skillMentions are the skills a prompt names as \skill-name, in order,
// once each: those the workspace has and offers to agent, the turn's.
func (w *Workspace) skillMentions(text, agent string) []*skills.Skill {
	var out []*skills.Skill
	seen := map[string]bool{}
	for _, m := range skillMentionRE.FindAllStringSubmatch(text, -1) {
		name := m[1]
		if seen[name] {
			continue
		}
		seen[name] = true
		if s, ok := w.skills.GetFor(agent, name); ok && s.OfferedTo(agent) {
			out = append(out, s)
		}
	}
	return out
}

// skillMentionNote is what goes to the model after a prompt that names
// skills as \skill-name: each one's instructions, as /skill-name sends
// them, and a meta skill's members to activate. The transcript keeps the
// prompt as typed. "" when it names none.
func (w *Workspace) skillMentionNote(text, agent string) string {
	return skillNote(w.skillMentions(text, agent))
}

// skillNote gives the agent each skill in list (its instructions, its
// references and a meta skill's members), as \skill-name sends them.
func skillNote(list []*skills.Skill) string {
	if len(list) == 0 {
		return ""
	}
	var b strings.Builder
	for _, s := range list {
		fmt.Fprintf(&b, "\n\n---\nThe user asked for the skill %q (\\%s). Use it for this request. Its instructions:\n\n%s", s.Name, s.Name, s.Content)
		if len(s.References) > 0 {
			fmt.Fprintf(&b, "\n\nIts references, read with read_skill_file: %s", strings.Join(s.References, ", "))
		}
		if len(s.Members) > 0 {
			fmt.Fprintf(&b, "\n\nIt combines these skills: activate each with activate_skill: %s", strings.Join(s.Members, ", "))
		}
	}
	return b.String()
}

// recordPromptSkill records a prompt-triggered skill application ("mention"
// for \skill-name or "command" for /skill-name) to OTel metrics and, for
// non-aside turns, persists it in the session's skill summary metadata.
func (w *Workspace) recordPromptSkill(ctx context.Context, st *session.Storage, sessionID string, aside bool, name, action, agentName string) {
	if name == "" {
		return
	}
	skillType, isMeta := w.skills.EffectiveSkillType(agentName, name)
	if skillType == 0 {
		skillType = skills.SkillTypeInstructions
	}
	observability.RecordSkillApplication(ctx, name, skillType, action, agentName, "", "ok")
	if !aside && st != nil && sessionID != "" {
		if err := st.RecordSkillUsage(sessionID, session.SkillUsageDelta{
			Name:        name,
			Type:        skillType,
			AppliedType: skills.SkillTypeInstructions,
			Activations: 1,
			Meta:        isMeta,
		}); err != nil {
			slog.DebugContext(ctx, "record prompt skill usage failed", "session", sessionID, "skill", name, "action", action, "error", err)
		}
	}
}
