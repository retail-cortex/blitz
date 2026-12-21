// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

// Background processes' notices (spec_027_parity PAR-TOOL-04):
// run_shell_command's notify and notify_pattern report a process's exit
// and matching lines to its session. A turn running there reads them with
// its next tool result, as a message sent while it runs; otherwise they
// wait for the session's next prompt, which the REPL starts when it's
// idle (TakeProcessNotices).

// maxNotices bounds what waits for a session.
const maxNotices = 50

// processNotice delivers a notice for session.
func (w *Workspace) processNotice(session, text string) {
	if session != "" && w.busy(session) && w.engine.Steer(session, "(background process) "+text) == nil {
		return
	}
	w.noticeMu.Lock()
	defer w.noticeMu.Unlock()
	if w.notices == nil {
		w.notices = map[string][]string{}
	}
	if len(w.notices[session]) < maxNotices {
		w.notices[session] = append(w.notices[session], text)
	}
}

// TakeProcessNotices removes and returns the notices waiting for session
// (the REPL starts a turn with them).
func (w *Workspace) TakeProcessNotices(session string) []string {
	w.noticeMu.Lock()
	defer w.noticeMu.Unlock()
	out := w.notices[session]
	delete(w.notices, session)
	return out
}
