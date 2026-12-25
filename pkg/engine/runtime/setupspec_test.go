// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package runtime

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// When the primary agent invokes a sub-agent in the foreground, its
// ask_user_question calls reach the person in the same turn and the primary
// agent carries on with its response.
func TestSubagentQuestionsReachThePerson(t *testing.T) {
	sub := NewMockLLM("gemini-3.8-flash",
		toolCall("ask_user_question", map[string]any{"question": "Which target should I verify?"}),
		textContent("Verified the target."))
	f := newEngineWith(t, fixtureOpts{opts: []Option{WithAgentModel("sentinel", sub)}},
		toolCall("invoke_agent", map[string]any{"agent_name": "sentinel", "prompt": "Verify the release target."}),
		textContent("Verification complete."))
	var asked []string
	f.tools.Hooks().SetUserPrompter(func(_ context.Context, q string, _ []string) (string, error) {
		asked = append(asked, q)
		return "Software", nil
	})

	got, err := functionResponses(t, f.eng, "s", "check it", WithAgent("conductor"))
	require.NoError(t, err)
	assert.Equal(t, []string{"Which target should I verify?"}, asked, "the sub-agent's question reached the person")
	require.NotNil(t, got["invoke_agent"], "no invoke_agent response")
	assert.Contains(t, got["invoke_agent"]["response"], "Verified the target.", "caller got the sub-agent's summary: %v", got["invoke_agent"])
	assert.Equal(t, 2, sub.Calls(), "the sub-agent asked, then finished")
	assert.Equal(t, 2, f.llm.Calls(), "caller invoked it, then carried on")
}
