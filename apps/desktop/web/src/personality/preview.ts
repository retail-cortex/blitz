/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { voices, workspaces } from "../api";
import { t } from "../i18n";
import { Player } from "../voice/audio";
import { voiceErrorText } from "../voice/useVoice";

/** PER-30: Preview with the selected Realtime voice, otherwise use the text model. */
export async function tryPersonality(workspace: string, text: string) {
  const voice = await voices.describeVoice({ workspace });
  if (!voice.enabled || voice.engine !== "openai") return workspaces.tryPersonality({ workspace, text });

  const player = new Player();
  let answer = "";
  try {
    for await (const m of voices.converse({ workspace, previewPersonalityText: text }, { signal: AbortSignal.timeout(30000) })) {
      if (m.error) throw new Error(m.error);
      if (m.audio.length) player.play(m.audio);
      if (m.said) answer += m.said.text;
      if (m.ended === "summary") {
        await player.closeAfterPlaying();
        return { question: t("desktop.personality.try_question"), answer: answer.trim() };
      }
      if (m.ended) break;
    }
  } catch (e) {
    throw new Error(voiceErrorText(e), { cause: e });
  } finally {
    player.close();
  }
  throw new Error(t("desktop.personality.preview_ended"));
}
