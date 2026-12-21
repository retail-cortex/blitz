// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package session

import (
	"encoding/json"
	"fmt"

	"github.com/retail-cortex/blitz/pkg/engine/jsonl"
)

// subagentsSuffix names a session's log of what its foreground sub-agents
// did: their own conversations are kept nowhere else.
const subagentsSuffix = ".subagents.jsonl"

// AppendSubagentEvent adds ev, an event of a sub-agent that session id ran
// in the foreground, to the session's sub-agent log (<id>.subagents.jsonl),
// so what the sub-agent did and asked can be read afterwards. The event
// names its agent (Author).
func (s *Storage) AppendSubagentEvent(id string, ev any) error {
	if err := ValidateID(id); err != nil {
		return err
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("encode sub-agent event: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return jsonl.Append(s.path(id, subagentsSuffix), filePerm, line)
}
