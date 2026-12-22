/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { useEffect, useRef, useState, type ReactNode } from "react";
import {
  mdiArchiveArrowDownOutline,
  mdiArchiveOutline,
  mdiArrowUp,
  mdiBrushVariant,
  mdiClose,
  mdiDatabaseOutline,
  mdiDeleteOutline,
  mdiFolderOutline,
  mdiImagePlusOutline,
  mdiKeyboardOutline,
  mdiLightningBolt,
  mdiNoteTextOutline,
  mdiPackageVariantClosed,
  mdiPlaylistPlus,
  mdiPuzzleOutline,
  mdiRecordCircleOutline,
  mdiSourcePull,
  mdiStop,
  mdiTableSearch,
} from "@mdi/js";
import { Icon, IconButton, Menu, type MenuEntry } from "@blitz/webui";
import { files, scratches, workspaces } from "../api";
import { failedUpload, pullRequestBlock, uploading, type Attachment, type WebBlock } from "../attachments";
import { commandArgHint, defaultCommandPick, groupCommands, matchCommands, type CommandArgOption, type CommandSpec } from "../commands";
import { chatConnections, DataMenu, DataResultDialog } from "../DataContext";
import { shouldFocusComposerTarget } from "../composerDock";
import { dbOptions, wantsDb, type DbConnection } from "../dbMentions";
import { configChangedEvent, openSettings, showView } from "../events";
import { fileIcon } from "../files/icons";
import { scratchMaxAttachBytes } from "../files/scratchTabs";
import { LargeScratchAttachDialog } from "../files/ScratchTypePicker";
import { ScratchScope } from "../gen/blitz/v1/scratch_pb";
import type { PullRequestItem, WorkspacePlugin } from "../gen/blitz/v1/workspace_pb";
import { language, t, tn } from "../i18n";
import { insertMention, isAttachablePath, mentionAt } from "../mentions";
import { pluginCompletionAt, pluginOptions, type PluginCompletion } from "../pluginComplete";
import { filterPrItems, insertPrMention, prMentionAt } from "../prMentions";
import { scratchOptions, wantsScratch, type ScratchMentionItem, type ScratchOption } from "../scratchMentions";
import { useSecretSuggest } from "../SecretSuggest";
import { shellLine } from "../shellRun";
import { insertSkill, skillAt, skillOptions, skillsFor } from "../skillMention";
import { kindIcon, webIcon } from "./icons";
import { QueuedPromptsBar } from "./QueuedPromptsBar";
import { CommandArgMenu, SlashCommandMenu } from "./SlashCommandMenu";
import type { QueuedPrompt } from "./usePromptQueue";
import type { StashedPrompt } from "./usePromptStash";

// The composer's keys, as a keyboard icon whose tooltip lists them (on
// hover, and on focus for the keyboard).
function KeyHint({ running }: { running: boolean }) {
  const text = running
    ? `${t("desktop.composer.queue_hint")} · ${t("desktop.composer.history_hint")}`
    : `${t("desktop.keys.enter")} ${t("desktop.keys.to_send")} · ${t("desktop.keys.shift")}+${t("desktop.keys.enter")} ${t("desktop.keys.new_line")} · ${t("desktop.composer.history_hint")} · ${t("desktop.stash.hint")} · ${t("desktop.composer.plan_hint")}`;
  return (
    <span className="key-hint" tabIndex={0} role="note" aria-label={text} data-tip={text}>
      <Icon path={mdiKeyboardOutline} size="sm" />
    </span>
  );
}

/** Stash popover menu in `.composer-bar` (Implements: DESK-08, DSK-115). */
function StashMenu({
  items,
  canStash,
  onStash,
  onRestore,
  onRemove,
  onClear,
}: {
  items: StashedPrompt[];
  canStash: boolean;
  onStash?: () => void;
  onRestore?: (id: string) => void;
  onRemove?: (id: string) => void;
  onClear?: () => void;
}) {
  const entries: MenuEntry[] = [];
  if (canStash && onStash) {
    entries.push({ label: t("desktop.stash.save_now"), icon: mdiArchiveArrowDownOutline, onSelect: onStash });
    if (items.length > 0) entries.push("divider");
  }
  if (items.length > 0) {
    entries.push({ heading: tn("desktop.stash.heading", items.length) });
    for (const item of items) {
      const firstLine = item.text.trim().split("\n")[0] ?? "";
      const label = firstLine.length > 60 ? `${firstLine.slice(0, 59)}…` : firstLine || tn("desktop.stash.attachments_only", item.attachments.length);
      const time = new Date(item.timestamp).toLocaleTimeString(language(), { hour: "2-digit", minute: "2-digit" });
      const detail = item.attachments.length > 0 ? `${time} · ${tn("desktop.stash.attachments_only", item.attachments.length)}` : time;
      entries.push({
        label,
        detail,
        onSelect: () => onRestore?.(item.id),
        ...(onRemove ? { actions: [{ icon: mdiDeleteOutline, label: t("desktop.stash.delete"), removes: true, onSelect: () => onRemove(item.id) }] } : {}),
      });
    }
    if (onClear) {
      entries.push("divider");
      entries.push({ label: t("desktop.stash.clear"), icon: mdiDeleteOutline, onSelect: onClear });
    }
  } else if (!canStash) {
    entries.push({ heading: t("desktop.stash.empty") });
  }

  const label = items.length > 0 ? tn("desktop.stash.button_count", items.length) : t("desktop.stash.button");
  return (
    <span className="stash-trigger">
      <Menu
        placement="up start"
        className="wide-menu"
        trigger={(p) => (
          <IconButton title="" icon={items.length > 0 ? mdiArchiveOutline : mdiArchiveArrowDownOutline} label={label} small {...p} />
        )}
        items={entries}
      />
      {items.length > 0 && (
        <span className="stash-badge" aria-hidden="true">
          {items.length}
        </span>
      )}
    </span>
  );
}

/** Chat message composer with slash-command, `@file`/`@db`, `\skill`, secret completions, queue/steer, and stash (Implements: DESK-08, DSK-113, DSK-114, DSK-115). */
export function Composer({
  commands,
  attachments,
  onAddFiles,
  onAddImagePath,
  onRemoveAttachment,
  onAddData,
  imagesOn,
  accept,
  draft,
  setDraft,
  running,
  dir,
  onSubmit,
  onSteer,
  onStop,
  queued = [],
  onEditQueued,
  onMoveQueued,
  onRemoveQueued,
  onPromoteQueued,
  stashed = [],
  onStash,
  onRestoreStashed,
  onRemoveStashed,
  onClearStashed,
  onHistoryPrev,
  onHistoryNext,
  onHistoryReset,
  historyBrowsing = false,
  voice,
}: {
  commands: CommandSpec[];
  attachments: Attachment[];
  onAddFiles: (files: File[]) => void;
  onAddImagePath: (path: string) => void;
  onRemoveAttachment: (key: string) => void;
  /** Adds a database, or a query's result, to the next message (spec_059_data DAT-41, DAT-42). */
  onAddData: (b: WebBlock) => void;
  imagesOn: boolean;
  accept: string; // the file picker's: what the model takes
  draft: string;
  setDraft: (t: string) => void;
  running: boolean;
  dir: string;
  onSubmit: (t: string) => void;
  /** Sends an immediate steering message while a turn runs (Mod+Enter / Steer now; Implements: DESK-08, DSK-114). */
  onSteer?: (t: string) => void;
  onStop: () => void;
  /** Follow-up prompts queued for the active session (Implements: DESK-08, DSK-113). */
  queued?: QueuedPrompt[];
  onEditQueued?: (id: string, text: string) => void;
  onMoveQueued?: (id: string, delta: -1 | 1) => void;
  onRemoveQueued?: (id: string) => void;
  onPromoteQueued?: (item: QueuedPrompt) => void;
  /** Stashed drafts persisted per workspace (Implements: DESK-08, DSK-115). */
  stashed?: StashedPrompt[];
  onStash?: () => void;
  onRestoreStashed?: (id: string) => void;
  onRemoveStashed?: (id: string) => void;
  onClearStashed?: () => void;
  /** Steps backward through session prompt & command history on ArrowUp. */
  onHistoryPrev?: (currentDraft: string) => string | null;
  /** Steps forward through session prompt & command history on ArrowDown. */
  onHistoryNext?: () => string | null;
  /** Resets active history browsing state on manual edit or submission. */
  onHistoryReset?: () => void;
  /** True while the composer is displaying a recalled history entry. */
  historyBrowsing?: boolean;
  /** The microphone, beside Send (spec_063_voice VOX-20). */
  voice?: ReactNode;
}) {
  const ref = useRef<HTMLTextAreaElement>(null);
  const picker = useRef<HTMLInputElement>(null);
  // Active immediately after an ArrowUp/ArrowDown history recall so consecutive
  // presses keep cycling past multiline or soft-wrapped commands until the user
  // types, pastes, clicks, or moves the caret manually.
  const historyStepping = useRef(false);
  useEffect(() => {
    if (!historyBrowsing) historyStepping.current = false;
  }, [historyBrowsing]);
  const [viewing, setViewing] = useState<WebBlock | null>(null);
  const busy = uploading(attachments);
  // An attachment that didn't upload is removed before sending, not left out.
  const failed = failedUpload(attachments);
  // Completing a command's name as it's typed, grouped as in /help.
  const matches = matchCommands(draft, commands);
  const commandSections = groupCommands(matches);
  const flatMatches = commandSections.flatMap((s) => s.commands);
  const defaultPick = flatMatches.length > 0 ? defaultCommandPick(draft, flatMatches) : 0;
  const [pick, setPick] = useState(defaultPick);
  // The draft Escape closed the menus on: forgotten once the draft
  // changes, so the same text typed again (a "/" in an emptied box) opens
  // them again.
  const [dismissed, setDismissed] = useState("");
  const menuOpen = flatMatches.length > 0 && dismissed !== draft;
  useEffect(() => {
    setPick(defaultPick);
    setDismissed((d) => (d === draft ? d : ""));
  }, [draft, defaultPick]);
  const complete = (c: CommandSpec) => {
    const next = `/${c.name}${c.args ? " " : ""}`;
    setDraft(next);
    setCaret(next.length);
    requestAnimationFrame(() => ref.current?.setSelectionRange(next.length, next.length));
  };
  // Completing `/plugin <name> <subcmd>` dynamically from WorkspaceService.ListWorkspacePlugins (Implements: DESK-12, DSK-127).
  const pluginTarget = menuOpen ? null : pluginCompletionAt(draft);
  const [pluginState, setPluginState] = useState<{ dir: string; plugins: WorkspacePlugin[]; ver: number }>({ dir: "", plugins: [], ver: 0 });
  const [pluginVer, setPluginVer] = useState(0);
  useEffect(() => {
    const onChanged = () => setPluginVer((v) => v + 1);
    window.addEventListener(configChangedEvent, onChanged);
    return () => window.removeEventListener(configChangedEvent, onChanged);
  }, []);
  useEffect(() => {
    if (!pluginTarget) return;
    if (pluginState.dir === dir && pluginState.ver === pluginVer) return;
    let live = true;
    workspaces.listWorkspacePlugins({ workspace: dir }).then(
      (r) => live && setPluginState({ dir, plugins: r.plugins, ver: pluginVer }),
      () => live && setPluginState({ dir, plugins: [], ver: pluginVer }),
    );
    return () => {
      live = false;
    };
  }, [!!pluginTarget, dir, pluginVer, pluginState.dir, pluginState.ver]); // eslint-disable-line react-hooks/exhaustive-deps
  const pluginFound = pluginTarget ? pluginOptions(draft, pluginState.dir === dir ? pluginState.plugins : []) : [];
  const pluginOpen = !!pluginTarget && pluginFound.length > 0 && dismissed !== draft;
  const choosePlugin = (opt: PluginCompletion) => {
    setDraft(opt.insert);
    setCaret(opt.insert.length);
    requestAnimationFrame(() => ref.current?.setSelectionRange(opt.insert.length, opt.insert.length));
  };
  // Completing an @mention: the workspace's files and folders.
  const [caret, setCaret] = useState(0);
  const mention = menuOpen || pluginOpen ? null : mentionAt(draft, caret);
  const [found, setFound] = useState<{ query: string; paths: string[] }>({ query: "", paths: [] });
  useEffect(() => {
    if (!mention) return;
    const query = mention.query;
    const searchQuery = /^[A-Za-z]:\\/.test(query) ? query.replace(/\\/g, "/") : query;
    let live = true;
    const timer = setTimeout(() => {
      files.findFiles({ workspace: dir, query: searchQuery, limit: 12, folders: true }).then(
        (r) => live && setFound({ query, paths: r.paths }),
        () => live && setFound({ query, paths: [] }),
      );
    }, 120);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [mention?.query, dir]); // eslint-disable-line react-hooks/exhaustive-deps
  // @db: completes the workspace's databases and their saved queries
  // (spec_059_data DAT-40), above the files.
  const dbWanted = !!mention && wantsDb(mention.query);
  const [dbConns, setDbConns] = useState<DbConnection[]>([]);
  useEffect(() => {
    if (!dbWanted) return;
    let live = true;
    workspaces.listConnectors({ workspace: dir }).then(
      (r) => live && setDbConns(chatConnections(r.connections)),
      () => live && setDbConns([]),
    );
    return () => {
      live = false;
    };
  }, [dbWanted, dir]);
  const dbFound = mention && dbWanted ? dbOptions(mention.query, dbConns) : [];
  // @scratch: and @global-scratch: complete persistent scratch files (Implements: SCR-12).
  const scratchWanted = !!mention && wantsScratch(mention.query);
  const [scratchItems, setScratchItems] = useState<{ ws: ScratchMentionItem[]; global: ScratchMentionItem[] }>({ ws: [], global: [] });
  const [largeScratchMention, setLargeScratchMention] = useState<{ opt: ScratchOption; token: NonNullable<typeof mention> } | null>(null);
  useEffect(() => {
    if (!scratchWanted || !scratches?.listScratches) return;
    let live = true;
    Promise.all([
      dir
        ? scratches.listScratches({ scope: ScratchScope.WORKSPACE, workspaceId: dir }).catch(() => ({ entries: [] }))
        : Promise.resolve({ entries: [] }),
      scratches.listScratches({ scope: ScratchScope.GLOBAL, workspaceId: "" }).catch(() => ({ entries: [] })),
    ]).then(([wsRes, globRes]) => {
      if (!live) return;
      setScratchItems({
        ws: wsRes.entries
          .filter((e) => e.ref?.name)
          .map((e) => ({ name: e.ref!.name, scope: "workspace", sizeBytes: Number(e.sizeBytes), languageId: e.languageId })),
        global: globRes.entries
          .filter((e) => e.ref?.name)
          .map((e) => ({ name: e.ref!.name, scope: "global", sizeBytes: Number(e.sizeBytes), languageId: e.languageId })),
      });
    });
    return () => {
      live = false;
    };
  }, [scratchWanted, dir]);
  const scratchFound =
    mention && scratchWanted
      ? scratchOptions(mention.query, scratchItems.ws, scratchItems.global, {
          workspace: t("desktop.scratches.badge"),
          global: t("desktop.scratches.badge_global_full"),
        })
      : [];
  const paths = mention && found.query === mention.query ? found.paths : [];
  const mentionCount = dbFound.length + scratchFound.length + paths.length;
  const mentionOpen = !!mention && mentionCount > 0 && dismissed !== draft;
  const choosePath = (path: string) => {
    if (!mention) return;
    const r = insertMention(draft, mention, path);
    setDraft(r.text);
    setCaret(r.caret);
    requestAnimationFrame(() => ref.current?.setSelectionRange(r.caret, r.caret));
    if (isAttachablePath(path)) onAddImagePath(path);
  };
  const chooseDb = (m: string) => {
    if (!mention) return;
    const r = insertMention(draft, mention, m);
    setDraft(r.text);
    setCaret(r.caret);
    requestAnimationFrame(() => ref.current?.setSelectionRange(r.caret, r.caret));
  };
  const insertScratchOption = (opt: ScratchOption, token: NonNullable<typeof mention>) => {
    const r = insertMention(draft, token, opt.mention);
    setDraft(r.text);
    setCaret(r.caret);
    requestAnimationFrame(() => ref.current?.setSelectionRange(r.caret, r.caret));
  };
  const chooseScratch = (opt: ScratchOption) => {
    if (!mention) return;
    if (opt.sizeBytes > scratchMaxAttachBytes) {
      setLargeScratchMention({ opt, token: mention });
      return;
    }
    insertScratchOption(opt, mention);
  };
  const chooseMention = (i: number) =>
    i < dbFound.length
      ? chooseDb(dbFound[i].mention)
      : i < dbFound.length + scratchFound.length
        ? chooseScratch(scratchFound[i - dbFound.length])
        : choosePath(paths[i - dbFound.length - scratchFound.length]);
  // Completing \skill-name: the skills the workspace sees.
  const skillToken = menuOpen || mention ? null : skillAt(draft, caret);
  const [skillList, setSkillList] = useState<{ name: string; description: string }[]>([]);
  useEffect(() => {
    if (skillToken) void skillsFor(dir).then(setSkillList);
  }, [!!skillToken, dir]); // eslint-disable-line react-hooks/exhaustive-deps
  const skillFound = skillToken ? skillOptions(skillToken.query, skillList) : [];
  const skillOpen = !!skillToken && skillFound.length > 0 && dismissed !== draft;
  const chooseSkill = (name: string) => {
    if (!skillToken) return;
    const r = insertSkill(draft, skillToken, name);
    setDraft(r.text);
    setCaret(r.caret);
    requestAnimationFrame(() => ref.current?.setSelectionRange(r.caret, r.caret));
  };
  // Completing #<number> PRs and issues (Implements: DESK-09, DSK-122).
  const prToken = menuOpen || mention || skillToken ? null : prMentionAt(draft, caret);
  const [prState, setPrState] = useState<{ dir: string; items: PullRequestItem[] }>({ dir: "", items: [] });
  useEffect(() => {
    if (!prToken) return;
    let live = true;
    const timer = setTimeout(() => {
      workspaces.listPullRequests({ workspace: dir, query: prToken.query, limit: 20, includeIssues: true }).then(
        (r) => live && setPrState({ dir, items: r.items }),
        () => live && setPrState({ dir, items: [] }),
      );
    }, 120);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [prToken?.query, dir]); // eslint-disable-line react-hooks/exhaustive-deps
  const prFound = prToken && prState.dir === dir ? filterPrItems(prToken.query, prState.items) : [];
  const prOpen = !!prToken && prFound.length > 0 && dismissed !== draft;
  const choosePr = (item: PullRequestItem) => {
    if (!prToken) return;
    const r = insertPrMention(draft, prToken, item.number);
    setDraft(r.text);
    setCaret(r.caret);
    requestAnimationFrame(() => ref.current?.setSelectionRange(r.caret, r.caret));
    const kind: "pull_request" | "issue" = item.kind === "issue" ? "issue" : "pull_request";
    onAddData(
      pullRequestBlock({
        number: item.number,
        title: item.title,
        kind,
        url: item.url,
        author: item.author,
        state: item.state,
        headBranch: item.headBranch,
        baseBranch: item.baseBranch,
        body: item.body,
        diffSummary: item.diffSummary,
      }),
    );
  };
  // Completing {secrets:…}: the workspace's and the global names.
  const secretSuggest = useSecretSuggest(draft, setDraft, ref, dir);
  // Suppress secret suggestions while viewing an unchanged recalled history draft.
  const secretSuppressed = dismissed !== "" && dismissed === draft;
  const secretOpen = secretSuggest.open && !secretSuppressed;
  // Command usage hint and argument completion for `/cmd …` (when not handled by /plugin or other mentions).
  const argHint = menuOpen || pluginTarget ? null : commandArgHint(draft, commands);
  const argOptions = argHint?.options ?? [];
  const argHintOpen = !!argHint && !pluginOpen && !mentionOpen && !skillOpen && !prOpen && !secretOpen && dismissed !== draft;
  const chooseArg = (opt: CommandArgOption) => {
    setDraft(opt.insert);
    setCaret(opt.insert.length);
    requestAnimationFrame(() => ref.current?.setSelectionRange(opt.insert.length, opt.insert.length));
  };
  // Keep the keyboard-selected completion option scrolled into view.
  const activeMenuRef = useRef<HTMLDivElement>(null);
  const activeMenuKind = menuOpen ? "cmd" : argHintOpen && argOptions.length > 0 ? "arg" : pluginOpen ? "plugin" : prOpen ? "pr" : skillOpen ? "skill" : mentionOpen ? "mention" : "";
  useEffect(() => {
    if (!activeMenuKind) return;
    activeMenuRef.current?.querySelector<HTMLElement>(".command-option.on")?.scrollIntoView?.({ block: "nearest" });
  }, [pick, draft, activeMenuKind]);
  const trackCaret = (e: { currentTarget: HTMLTextAreaElement }) => {
    setCaret(e.currentTarget.selectionStart ?? 0);
    secretSuggest.trackCaret(e);
  };
  const applyRecalled = (recalled: string) => {
    historyStepping.current = true;
    // Suppress completion popups for the recalled draft until the user edits it.
    setDismissed(recalled);
    setDraft(recalled);
    setCaret(recalled.length);
    requestAnimationFrame(() => {
      const el = ref.current;
      if (el) el.setSelectionRange(recalled.length, recalled.length);
    });
  };
  // Grow with the text, up to a limit.
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(el.scrollHeight, 280)}px`;
  }, [draft]);
  useEffect(() => {
    if (draft) ref.current?.focus();
  }, [draft]);
  const send = () => {
    const text = draft.trim();
    if (!text || busy || failed) return;
    historyStepping.current = false;
    onHistoryReset?.();
    setDraft("");
    onSubmit(text);
  };
  const steerNow = () => {
    const text = draft.trim();
    if (!text) return;
    historyStepping.current = false;
    onHistoryReset?.();
    setDraft("");
    (onSteer ?? onSubmit)(text);
  };
  const canStash = !!draft.trim() || attachments.length > 0;
  return (
    <div
      className={`composer ${running ? "running" : ""}`}
      onMouseDown={(e) => {
        if (e.button === 0 && shouldFocusComposerTarget(e.target as HTMLElement | null)) {
          e.preventDefault();
          ref.current?.focus();
        }
      }}
    >
      {menuOpen && <SlashCommandMenu menuRef={activeMenuRef} sections={commandSections} pick={pick} onSelect={complete} />}
      {argHintOpen && argHint && <CommandArgMenu menuRef={activeMenuRef} hint={argHint} pick={pick} onSelect={chooseArg} />}
      {pluginOpen && (
        <div ref={activeMenuRef} className="command-menu" role="listbox" aria-label={t("desktop.plugin.autocomplete_label")}>
          {pluginFound.map((opt, i) => (
            <button
              key={opt.key}
              role="option"
              aria-selected={i === pick}
              className={`command-option ${i === pick ? "on" : ""}`}
              onMouseDown={(e) => {
                e.preventDefault(); // keep the focus in the field
                choosePlugin(opt);
              }}
            >
              <Icon path={mdiPackageVariantClosed} size="sm" />
              <code>{opt.display}</code>
              <span className="spacer ellipsis muted t-body-sm">{opt.detail}</span>
            </button>
          ))}
          <div className="command-hint t-body-sm muted">
            <kbd>↑</kbd>
            <kbd>↓</kbd> {t("desktop.keys.choose")} · <kbd>{t("desktop.keys.tab")}</kbd> {t("desktop.keys.complete")} · <kbd>{t("desktop.keys.esc")}</kbd> {t("desktop.keys.close")}
          </div>
        </div>
      )}
      {!menuOpen && !pluginOpen && !mentionOpen && !skillOpen && !prOpen && !secretSuppressed && secretSuggest.menu}
      {prOpen && (
        <div ref={activeMenuRef} className="command-menu" role="listbox" aria-label={t("desktop.pr.mention")}>
          {prFound.map((it, i) => (
            <button
              key={`${it.kind}-${it.number}`}
              role="option"
              aria-selected={i === pick}
              className={`command-option ${i === pick ? "on" : ""}`}
              onMouseDown={(e) => {
                e.preventDefault(); // keep the focus in the field
                choosePr(it);
              }}
            >
              <Icon path={it.kind === "issue" ? mdiRecordCircleOutline : mdiSourcePull} size="sm" />
              <code>#{it.number}</code>
              <span className="spacer ellipsis t-body-sm">{it.title}</span>
              <span className="chip static command-source">{t(it.kind === "issue" ? "desktop.pr.kind_issue" : "desktop.pr.kind_pr")}</span>
            </button>
          ))}
          <div className="command-hint t-body-sm muted">
            <kbd>↑</kbd>
            <kbd>↓</kbd> {t("desktop.keys.choose")} · <kbd>{t("desktop.keys.tab")}</kbd> {t("desktop.pr.mention_add")} · <kbd>{t("desktop.keys.esc")}</kbd> {t("desktop.keys.close")}
          </div>
        </div>
      )}
      {skillOpen && (
        <div ref={activeMenuRef} className="command-menu" role="listbox" aria-label={t("desktop.skills.mention")}>
          {skillFound.map((s, i) => (
            <button
              key={s.name}
              role="option"
              aria-selected={i === pick}
              className={`command-option ${i === pick ? "on" : ""}`}
              onMouseDown={(e) => {
                e.preventDefault(); // keep the focus in the field
                chooseSkill(s.name);
              }}
            >
              <Icon path={mdiPuzzleOutline} size="sm" />
              <code>\{s.name}</code>
              <span className="spacer ellipsis muted t-body-sm">{s.description}</span>
            </button>
          ))}
          <div className="command-hint t-body-sm muted">
            <kbd>↑</kbd>
            <kbd>↓</kbd> {t("desktop.keys.choose")} · <kbd>{t("desktop.keys.tab")}</kbd> {t("desktop.skills.mention_add")} · <kbd>{t("desktop.keys.esc")}</kbd> {t("desktop.keys.close")}
          </div>
        </div>
      )}
      {mentionOpen && (
        <div ref={activeMenuRef} className="command-menu" role="listbox" aria-label={t("desktop.mention.files")}>
          {dbFound.map((o, i) => (
            <button
              key={o.mention}
              role="option"
              aria-selected={i === pick}
              className={`command-option ${i === pick ? "on" : ""}`}
              onMouseDown={(e) => {
                e.preventDefault(); // keep the focus in the field
                chooseDb(o.mention);
              }}
            >
              <Icon path={o.query ? mdiTableSearch : mdiDatabaseOutline} size="sm" />
              <code>@{o.mention}</code>
              <span className="spacer ellipsis muted t-body-sm">{o.detail}</span>
            </button>
          ))}
          {scratchFound.map((o, j) => {
            const i = j + dbFound.length;
            return (
              <button
                key={o.mention}
                role="option"
                aria-selected={i === pick}
                className={`command-option ${i === pick ? "on" : ""}`}
                onMouseDown={(e) => {
                  e.preventDefault(); // keep the focus in the field
                  chooseScratch(o);
                }}
              >
                <Icon path={mdiNoteTextOutline} size="sm" />
                <code>@{o.mention}</code>
                <span className="spacer ellipsis muted t-body-sm">{o.detail}</span>
              </button>
            );
          })}
          {paths.map((p, j) => {
            const i = j + dbFound.length + scratchFound.length;
            return (
              <button
                key={p}
                role="option"
                aria-selected={i === pick}
                className={`command-option ${i === pick ? "on" : ""}`}
                onMouseDown={(e) => {
                  e.preventDefault(); // keep the focus in the field
                  choosePath(p);
                }}
              >
                <Icon path={p.endsWith("/") ? mdiFolderOutline : fileIcon(p.slice(p.lastIndexOf("/", p.length - 2) + 1))} size="sm" />
                <span className="mono ellipsis">{p}</span>
              </button>
            );
          })}
          <div className="command-hint t-body-sm muted">
            <kbd>↑</kbd>
            <kbd>↓</kbd> {t("desktop.keys.choose")} · <kbd>{t("desktop.keys.tab")}</kbd> {t("desktop.mention.add")} · <kbd>{t("desktop.keys.esc")}</kbd> {t("desktop.keys.close")}
          </div>
        </div>
      )}
      {queued.length > 0 && onEditQueued && onMoveQueued && onRemoveQueued && (
        <QueuedPromptsBar
          items={queued}
          running={running}
          onEdit={onEditQueued}
          onMove={onMoveQueued}
          onRemove={onRemoveQueued}
          onSteerNow={onPromoteQueued}
        />
      )}
      {attachments.length > 0 && (
        <div className="attachments">
          {attachments.map((a) => (
            <div
              key={a.key}
              className={`attachment ${a.error ? "failed" : ""} ${a.web?.table ? "clickable" : ""} ${a.web?.kind === "citation" ? "citation" : ""} ${a.web?.kind === "review_comment" ? "review-comment" : ""} ${a.web?.kind === "web_element" ? "web-element" : ""} ${a.web?.kind === "pull_request" ? "pull-request" : ""} ${a.web?.kind === "issue" ? "issue" : ""} ${a.web?.kind === "scratch" ? "scratch" : ""} ${a.web?.kind === "global_scratch" ? "global-scratch" : ""}`}
              title={a.error || `${a.name}${a.detail ? ` · ${a.detail}` : ""}`}
              onClick={a.web?.table ? () => setViewing(a.web!) : undefined}
            >
              {a.url ? <img src={a.url} alt="" /> : <Icon path={a.web ? webIcon(a.web.kind) : kindIcon(a.kind ?? (a.document ? "document" : "image"))} />}
              <span className="attachment-text">
                <span className="ellipsis">{a.name}</span>
                <small className={a.error ? "error-text ellipsis" : "muted ellipsis"}>{a.error || a.detail || t("desktop.attach.uploading")}</small>
              </span>
              <IconButton icon={mdiClose} label={t("desktop.attach.remove", { name: a.name })} small onClick={() => onRemoveAttachment(a.key)} />
            </div>
          ))}
        </div>
      )}
      {viewing && <DataResultDialog block={viewing} onClose={() => setViewing(null)} />}
      {largeScratchMention && (
        <LargeScratchAttachDialog
          name={largeScratchMention.opt.name}
          sizeBytes={largeScratchMention.opt.sizeBytes}
          onConfirm={() => {
            const pending = largeScratchMention;
            setLargeScratchMention(null);
            insertScratchOption(pending.opt, pending.token);
          }}
          onClose={() => setLargeScratchMention(null)}
        />
      )}
      {/* The prompt mark: shown only when pinned (composerDock.ts). */}
      <span className="composer-mark" aria-hidden="true">
        ›
      </span>
      <textarea
        ref={ref}
        value={draft}
        rows={1}
        className={shellLine(draft).shell ? "shell-mode" : undefined}
        onChange={(e) => {
          historyStepping.current = false;
          onHistoryReset?.();
          setDraft(e.target.value);
          trackCaret(e);
        }}
        onMouseDown={() => {
          historyStepping.current = false;
        }}
        onSelect={trackCaret}
        onPaste={(e) => {
          historyStepping.current = false;
          onHistoryReset?.();
          const files = Array.from(e.clipboardData.files);
          if (files.length) {
            e.preventDefault();
            onAddFiles(files);
          }
        }}
        onKeyDown={(e) => {
          // Implements: DESK-08, DSK-115 — Cmd/Ctrl+S stashes current draft and attachments.
          if ((e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === "s") {
            e.preventDefault();
            e.stopPropagation();
            if (canStash) onStash?.();
            return;
          }
          if (!menuOpen && !pluginOpen && !mentionOpen && !skillOpen && !prOpen && !secretSuppressed && secretSuggest.onKeyDown(e)) return;
          if (pluginOpen && !e.nativeEvent.isComposing) {
            const n = pluginFound.length;
            const chosen = pluginFound[Math.min(pick, n - 1)];
            if (e.key === "ArrowDown" || e.key === "ArrowUp") {
              e.preventDefault();
              setPick((p) => (p + (e.key === "ArrowDown" ? 1 : n - 1)) % n);
              return;
            }
            if (e.key === "Escape") {
              e.preventDefault();
              setDismissed(draft);
              return;
            }
            if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey && !chosen.exact)) {
              e.preventDefault();
              choosePlugin(chosen);
              return;
            }
          }
          if (prOpen && !e.nativeEvent.isComposing) {
            const n = prFound.length;
            if (e.key === "ArrowDown" || e.key === "ArrowUp") {
              e.preventDefault();
              setPick((p) => (p + (e.key === "ArrowDown" ? 1 : n - 1)) % n);
              return;
            }
            if (e.key === "Escape") {
              e.preventDefault();
              setDismissed(draft);
              return;
            }
            if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey)) {
              e.preventDefault();
              choosePr(prFound[Math.min(pick, n - 1)]);
              return;
            }
          }
          if (skillOpen && !e.nativeEvent.isComposing) {
            const n = skillFound.length;
            if (e.key === "ArrowDown" || e.key === "ArrowUp") {
              e.preventDefault();
              setPick((p) => (p + (e.key === "ArrowDown" ? 1 : n - 1)) % n);
              return;
            }
            if (e.key === "Escape") {
              e.preventDefault();
              setDismissed(draft);
              return;
            }
            if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey)) {
              e.preventDefault();
              chooseSkill(skillFound[Math.min(pick, n - 1)].name);
              return;
            }
          }
          if (mentionOpen && !e.nativeEvent.isComposing) {
            const n = mentionCount;
            if (e.key === "ArrowDown" || e.key === "ArrowUp") {
              e.preventDefault();
              setPick((p) => (p + (e.key === "ArrowDown" ? 1 : n - 1)) % n);
              return;
            }
            if (e.key === "Escape") {
              e.preventDefault();
              setDismissed(draft);
              return;
            }
            if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey)) {
              e.preventDefault();
              chooseMention(Math.min(pick, n - 1));
              return;
            }
          }
          if (argHintOpen && !e.nativeEvent.isComposing) {
            if (e.key === "Escape") {
              e.preventDefault();
              setDismissed(draft);
              return;
            }
            if (argOptions.length > 0) {
              const n = argOptions.length;
              const chosen = argOptions[Math.min(pick, n - 1)];
              if (e.key === "ArrowDown" || e.key === "ArrowUp") {
                e.preventDefault();
                setPick((p) => (p + (e.key === "ArrowDown" ? 1 : n - 1)) % n);
                return;
              }
              if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey && !chosen.exact)) {
                e.preventDefault();
                chooseArg(chosen);
                return;
              }
            } else if (e.key === "Tab") {
              e.preventDefault();
              return;
            }
          }
          if (menuOpen && !e.nativeEvent.isComposing) {
            const chosen = flatMatches[Math.min(pick, flatMatches.length - 1)];
            if (e.key === "ArrowDown" || e.key === "ArrowUp") {
              e.preventDefault();
              setPick((p) => (p + (e.key === "ArrowDown" ? 1 : flatMatches.length - 1)) % flatMatches.length);
              return;
            }
            if (e.key === "Escape") {
              e.preventDefault();
              setDismissed(draft);
              return;
            }
            // Tab completes; Enter completes too, unless the name is already whole.
            if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey && draft.trim().toLowerCase() !== `/${chosen.name}`)) {
              e.preventDefault();
              complete(chosen);
              return;
            }
          }
          const anyMenuOpen = menuOpen || argHintOpen || pluginOpen || mentionOpen || skillOpen || prOpen || secretOpen;
          if (
            !anyMenuOpen &&
            !e.nativeEvent.isComposing &&
            !e.metaKey &&
            !e.ctrlKey &&
            !e.altKey &&
            !e.shiftKey &&
            (e.key === "ArrowUp" || e.key === "ArrowDown")
          ) {
            const el = e.currentTarget;
            const start = el.selectionStart ?? 0;
            const end = el.selectionEnd ?? 0;
            const noSelection = start === end;
            if (e.key === "ArrowUp" && onHistoryPrev) {
              const onFirstLine = noSelection && !draft.slice(0, start).includes("\n");
              if (historyStepping.current || onFirstLine) {
                const recalled = onHistoryPrev(draft);
                if (recalled !== null) {
                  e.preventDefault();
                  applyRecalled(recalled);
                  return;
                }
              }
            }
            if (e.key === "ArrowDown" && onHistoryNext && (historyBrowsing || historyStepping.current)) {
              const onLastLine = noSelection && !draft.slice(end).includes("\n");
              if (historyStepping.current || onLastLine) {
                const recalled = onHistoryNext();
                if (recalled !== null) {
                  e.preventDefault();
                  applyRecalled(recalled);
                  return;
                }
                historyStepping.current = false;
              }
            }
          }
          if (
            e.key === "ArrowLeft" ||
            e.key === "ArrowRight" ||
            e.key === "ArrowUp" ||
            e.key === "ArrowDown" ||
            e.key === "Home" ||
            e.key === "End" ||
            e.key === "PageUp" ||
            e.key === "PageDown"
          ) {
            historyStepping.current = false;
          }
          // Implements: DESK-08, DSK-114 — Mod+Enter immediately steers while a turn runs.
          if (e.key === "Enter" && (e.metaKey || e.ctrlKey) && !e.altKey && !e.nativeEvent.isComposing) {
            e.preventDefault();
            if (running) steerNow();
            else send();
            return;
          }
          if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
            e.preventDefault();
            send();
          }
        }}
        placeholder={running ? t("desktop.composer.queue_placeholder") : t("desktop.composer.ask")}
        aria-label={t("desktop.composer.message")}
      />
      <div className="composer-bar">
        {/* Implements: DESK-08, DSK-113 — keep attachment and data-context buttons enabled while running. */}
        {imagesOn && (
          <>
            <IconButton title="" icon={mdiImagePlusOutline} label={t("desktop.attach")} small onClick={() => picker.current?.click()} />
            <input
              ref={picker}
              type="file"
              accept={accept}
              multiple
              hidden
              onChange={(e) => {
                onAddFiles(Array.from(e.target.files ?? []));
                e.target.value = "";
              }}
            />
          </>
        )}
        {!running && <IconButton title="" icon={mdiBrushVariant} label={t("desktop.composer.make_picture")} small onClick={() => showView({ dir, view: "pictures" })} />}
        <DataMenu dir={dir} onAdd={onAddData} onConnect={() => openSettings({ section: "connectors" })} />
        {(onStash || stashed.length > 0) && (
          <StashMenu
            items={stashed}
            canStash={canStash}
            onStash={onStash}
            onRestore={onRestoreStashed}
            onRemove={onRemoveStashed}
            onClear={onClearStashed}
          />
        )}
        {shellLine(draft).shell && <span className="t-body-sm shell-text ellipsis">{t("desktop.shell.hint")}</span>}
        <span className="spacer" />
        <KeyHint running={running} />
        {voice}
        {running && <IconButton title="" icon={mdiStop} label={t("desktop.stop")} variant="tonal" onClick={onStop} />}
        {running && (
          <IconButton
            title=""
            icon={mdiLightningBolt}
            label={t("desktop.composer.steer_now")}
            variant="tonal"
            disabled={!draft.trim()}
            onClick={steerNow}
          />
        )}
        <IconButton
          title=""
          icon={running ? mdiPlaylistPlus : mdiArrowUp}
          label={busy ? t("desktop.uploading") : failed ? t("desktop.attach.failed") : running ? t("desktop.composer.queue") : t("desktop.send")}
          variant="filled"
          disabled={!draft.trim() || busy || failed}
          onClick={send}
        />
      </div>
    </div>
  );
}
