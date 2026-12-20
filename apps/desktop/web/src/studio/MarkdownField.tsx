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

import { lazy, Suspense, useId, useState, type ReactNode, type RefObject } from "react";
import { Segmented } from "@blitz/webui";
import { t } from "../i18n";
import type { VisualReviewComment } from "../files/visual/reviewComment";
import type { SpecReviewComment } from "../gen/blitz/v1/workspace_pb";
import { SuggestTextarea } from "../SecretSuggest";

const VisualEditor = lazy(() => import("../files/visual/VisualEditor").then((m) => ({ default: m.VisualEditor })));

/** How a Markdown field is shown: rendered, or its text. */
export type MarkdownView = "visual" | "source";

// The view last chosen, for the next field opened: one choice holds
// across Studio until the window reloads.
let lastView: MarkdownView = "visual";

const noop = () => {};

/**
 * A Markdown field in a Studio form (an agent's instructions, a skill's,
 * a rule, a guardrail, a job's prompt, a workflow step's, a spec; spec_040
 * STU-05a): Visual edits it rendered, as the editor's Visual (spec_037),
 * Source as text with secret suggestions. Tools (Redraft) sit under it,
 * on the right.
 */
export function MarkdownField({
  label,
  supporting,
  error,
  value,
  onValue,
  dir = "",
  path = "prompt.md",
  workspace = "",
  placeholder,
  rows = 8,
  height,
  disabled,
  tools,
  headerTools,
  defaultView,
  view: controlledView,
  onViewChange,
  textareaRef,
  textareaClassName,
  visualFallback = null,
  onSave,
  onComment,
  allowBlocking,
  comments,
  onResolveComment,
  onAttachComment,
  onDeleteComment,
  commentTriggerRef,
}: {
  label: string;
  supporting?: ReactNode;
  error?: string;
  value: string;
  onValue: (v: string) => void;
  /** The workspace's folder: links and pictures are relative to path in it. */
  dir?: string;
  path?: string;
  /** The workspace whose secrets Source suggests ("" for none). */
  workspace?: string;
  placeholder?: string;
  rows?: number;
  /** Visual's height, in pixels (else from rows). */
  height?: number;
  disabled?: boolean;
  /** Under the field, on the right: Redraft and the like. */
  tools?: ReactNode;
  /** In the header row, beside the Visual | Source toggle (e.g. Edited / Reset). */
  headerTools?: ReactNode;
  /** Initial view when isolated from Studio's shared lastView. */
  defaultView?: MarkdownView;
  /** Controlled Visual | Source view (does not overwrite Studio's shared lastView). */
  view?: MarkdownView;
  /** Called whenever the user switches between Visual and Source. */
  onViewChange?: (v: MarkdownView) => void;
  /** Ref to the Source-mode textarea element (e.g. to read selection offsets). */
  textareaRef?: RefObject<HTMLTextAreaElement | null>;
  /** Extra class name(s) applied to the Source-mode textarea. */
  textareaClassName?: string;
  /** Fallback shown while the lazy VisualEditor chunk loads. */
  visualFallback?: ReactNode;
  /** ⌘S in Visual. */
  onSave?: () => void;
  /** Handles an inline review comment from VisualEditor (Implements: REV-01). */
  onComment?: (c: VisualReviewComment) => void;
  /** Offers a "Blocking" checkbox in VisualEditor's comment popover (Implements: REV-04). */
  allowBlocking?: boolean;
  /** Existing spec review comments rendered inline inside VisualEditor. */
  comments?: readonly SpecReviewComment[];
  /** Resolves or reopens an inline spec review comment. */
  onResolveComment?: (id: string, resolved: boolean, resolution: string) => Promise<void> | void;
  /** Attaches an inline spec review comment to the chat composer. */
  onAttachComment?: (c: SpecReviewComment) => void;
  /** Deletes an inline review comment inside VisualEditor. */
  onDeleteComment?: (id: string) => void;
  /** Optional ref populated with a trigger to open VisualEditor's inline comment popover. */
  commentTriggerRef?: RefObject<(() => void) | null>;
}) {
  const id = useId();
  const controlled = controlledView !== undefined;
  const isolated = controlled || onViewChange !== undefined || defaultView !== undefined;
  const [innerView, setInnerView] = useState<MarkdownView>(defaultView ?? lastView);
  const view = controlled ? controlledView : innerView;
  const canVisual = !disabled && (!!dir || isolated);
  const visual = view === "visual" && canVisual;
  const switchView = (v: MarkdownView) => {
    if (!isolated) lastView = v;
    if (!controlled) setInnerView(v);
    onViewChange?.(v);
  };
  const sourceClass = textareaClassName ? `input agent-prompt ${textareaClassName}` : "input agent-prompt";
  return (
    <div className="field markdown-field">
      <div className="row markdown-field-head">
        <label htmlFor={id} className="spacer">
          {label}
        </label>
        {headerTools}
        {canVisual && (
          <Segmented<MarkdownView>
            small
            label={t("desktop.files.view_as")}
            value={view}
            options={[
              { value: "visual", label: t("desktop.files.visual") },
              { value: "source", label: t("desktop.files.source") },
            ]}
            onChange={switchView}
          />
        )}
      </div>
      {visual ? (
        <div id={id} className="preview preview-markdown visual-host markdown-field-visual" style={{ height: height ?? Math.max(200, rows * 26 + 64), ["--placeholder" as string]: JSON.stringify(placeholder ?? "") }}>
          <Suspense fallback={visualFallback}>
            <VisualEditor
              dir={dir}
              path={path}
              text={value}
              onChange={onValue}
              onSave={onSave ?? noop}
              autoFocus={false}
              onComment={onComment}
              allowBlocking={allowBlocking}
              comments={comments}
              onResolveComment={onResolveComment}
              onAttachComment={onAttachComment}
              onDeleteComment={onDeleteComment}
              commentTriggerRef={commentTriggerRef}
            />
          </Suspense>
        </div>
      ) : (
        <SuggestTextarea
          id={id}
          textareaRef={textareaRef}
          className={sourceClass}
          value={value}
          rows={rows}
          spellCheck={false}
          placeholder={placeholder}
          disabled={disabled}
          onValue={onValue}
          workspace={workspace}
        />
      )}
      {error ? <span className="supporting error-text">{error}</span> : supporting && <span className="supporting">{supporting}</span>}
      {tools && <div className="row markdown-field-tools">{tools}</div>}
    </div>
  );
}
