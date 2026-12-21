/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { showView } from "../events";
import { ModelFile } from "../ModelFile";
import { ShellCard } from "../ShellCard";
import { EntryView, ToolGroup } from "./MessageEntries";
import { JobCard, ReflectCard, SelfImproveCard, TaskCard } from "./StatusCards";
import { groupTools, type Entry } from "../turns";

/** Renders the stream of entries and tool results in the conversation. */
export function ConversationStream({
  shown,
  running,
  turnStart,
  expandTools = false,
  dir,
  sessionId,
  sessionTitle,
  answers,
  stopShell,
  rewind,
  setDraft,
}: {
  shown: Entry[];
  running: boolean;
  turnStart: number;
  expandTools?: boolean;
  dir: string;
  sessionId: string;
  sessionTitle?: string;
  answers: Map<number, string>;
  stopShell: (id: string) => void;
  rewind: (index: number, mode: string, force?: boolean) => void;
  setDraft: (d: string) => void;
}) {
  return (
    <>
      {groupTools(shown).map((g) =>
        g.kind === "tools" ? (
          <div key={g.at}>
            <ToolGroup tools={g.tools} live={running && g.at >= turnStart} expandTools={expandTools} />
            {g.tools.map((x) =>
              x.name === "invoke_agent" && typeof x.result?.task_id === "string" ? (
                <TaskCard key={x.result.task_id} dir={dir} sessionId={sessionId} id={x.result.task_id} />
              ) : x.name === "create_job" && typeof x.result?.name === "string" && x.result.paused === true ? (
                <JobCard key={`job-${x.result.name}`} dir={dir} name={x.result.name} />
              ) : x.name === "generate_image" && typeof x.result?.image_uri === "string" && typeof x.result.path === "string" ? (
                <ModelFile
                  key={x.result.image_uri}
                  dir={dir}
                  entry={{ kind: "file", uri: x.result.image_uri, name: x.result.path, mime: String(x.result.mime_type ?? "image/png"), size: Number(x.result.bytes ?? 0) }}
                  onPictures={typeof x.result.picture_session === "string" ? () => showView({ dir, view: "pictures", picture: { session: String(x.result?.picture_session) } }) : undefined}
                />
              ) : null,
            )}
          </div>
        ) : g.entry.kind === "reflect" ? (
          <ReflectCard key={g.at} dir={dir} patterns={g.entry.patterns} />
        ) : g.entry.kind === "selfImprove" ? (
          <SelfImproveCard key={g.at} dir={dir} sessionId={sessionId} due={g.entry} />
        ) : g.entry.kind === "file" ? (
          <ModelFile key={g.at} dir={dir} entry={g.entry} />
        ) : g.entry.kind === "shell" ? (
          <ShellCard key={g.entry.id} entry={g.entry} onStop={stopShell} />
        ) : (
          <EntryView key={g.at} entry={g.entry} turn={answers.get(g.at)} dir={dir} turnTitle={sessionTitle} running={running} onRewind={rewind} onEdit={setDraft} />
        ),
      )}
    </>
  );
}
