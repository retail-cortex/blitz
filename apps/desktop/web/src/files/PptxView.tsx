/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Native interactive PowerPoint (.pptx) previewer: renders parsed SlideDeck JSON
// from FileService.ReadPreview as accessible React elements with Blitz Light/Dark
// glass styling, keyboard navigation, thumbnail overview, and speaker notes.
import { useMemo, useState, type ReactNode } from "react";
import { mdiChevronLeft, mdiChevronRight, mdiCommentTextOutline, mdiOpenInNew, mdiViewGridOutline } from "@mdi/js";
import { Button, IconButton } from "@blitz/webui";
import { t } from "../i18n";

interface PptxMetric {
  Value?: string;
  Label?: string;
  Delta?: string;
  Positive?: boolean | null;
}

interface PptxColumn {
  Header?: string;
  Items?: string[];
  ImageAlt?: string;
  ImageData?: string;
  ImageExt?: string;
}

interface PptxStep {
  Number?: number;
  Title?: string;
  Detail?: string;
}

interface PptxSlide {
  Index?: number;
  Layout?: string;
  Title?: string;
  Subhead?: string;
  Bullets?: string[];
  Columns?: PptxColumn[];
  Metrics?: PptxMetric[];
  Steps?: PptxStep[];
  QuoteText?: string;
  QuoteAuthor?: string;
  SpeakerNotes?: string;
  ImageAlt?: string;
  ImageData?: string;
  ImageExt?: string;
}

function imageDataSrc(data?: string, ext?: string): string {
  if (!data || !ext) return "";
  const e = ext.toLowerCase();
  const mime = e === "png" ? "image/png" : e === "jpg" || e === "jpeg" ? "image/jpeg" : e === "gif" ? "image/gif" : "";
  return mime ? `data:${mime};base64,${data}` : "";
}

interface PptxTheme {
  name?: string;
  primary_color?: string;
  secondary_color?: string;
  accent_color?: string;
  background_color?: string;
  surface_color?: string;
  border_color?: string;
  code_bg_color?: string;
  glow_a_color?: string;
  glow_b_color?: string;
  glow_c_color?: string;
  text_color?: string;
  text_muted_color?: string;
  dark_mode?: boolean;
}

interface PptxDeck {
  Title?: string;
  Subtitle?: string;
  Author?: string;
  Date?: string;
  AspectRatio?: string;
  Theme?: PptxTheme;
  Slides?: PptxSlide[];
}

/** Parses inline `code` and **bold** runs into plain React nodes (no raw HTML). */
function renderInline(text: string): ReactNode[] {
  const out: ReactNode[] = [];
  let i = 0;
  let key = 0;
  let plain = "";
  const flush = () => {
    if (plain) {
      out.push(plain);
      plain = "";
    }
  };
  while (i < text.length) {
    if (text[i] === "`") {
      const end = text.indexOf("`", i + 1);
      if (end > i) {
        flush();
        out.push(
          <code key={key++} className="pptx-code">
            {text.slice(i + 1, end)}
          </code>,
        );
        i = end + 1;
        continue;
      }
    }
    if (text.startsWith("**", i)) {
      const end = text.indexOf("**", i + 2);
      if (end > i + 1) {
        flush();
        out.push(<strong key={key++}>{text.slice(i + 2, end)}</strong>);
        i = end + 2;
        continue;
      }
    }
    plain += text[i++];
  }
  flush();
  return out;
}

function SlideBullets({ items }: { items: string[] }) {
  return (
    <ul className="pptx-list">
      {items.map((item, idx) => (
        <li key={`${idx}-${item.slice(0, 16)}`}>{renderInline(item)}</li>
      ))}
    </ul>
  );
}

function SlideBody({ slide, deck }: { slide: PptxSlide; deck: PptxDeck }) {
  const layout = (slide.Layout || "content").toLowerCase();
  if (layout === "title") {
    const imgSrc = imageDataSrc(slide.ImageData, slide.ImageExt);
    return (
      <div className={`pptx-card pptx-title-hero${imgSrc ? " has-img" : ""}`}>
        <div>
          <div className="pptx-kicker">{[deck.Theme?.name || "Presentation", deck.Date].filter(Boolean).join(" • ")}</div>
          <h2 className="pptx-hero-title">{renderInline(slide.Title || deck.Title || "")}</h2>
          {(slide.Subhead || deck.Subtitle) && <p className="pptx-subtitle">{renderInline(slide.Subhead || deck.Subtitle || "")}</p>}
          {deck.Author && <p className="pptx-author">{deck.Author}</p>}
        </div>
        {imgSrc && <div className="pptx-img-frame"><img className="pptx-img" src={imgSrc} alt={slide.ImageAlt || slide.Title || ""} /></div>}
      </div>
    );
  }
  if (layout === "section") {
    return (
      <div className="pptx-section-hero">
        <h2 className="pptx-hero-title">{renderInline(slide.Title || "")}</h2>
        {slide.Subhead && <p className="pptx-subtitle">{renderInline(slide.Subhead)}</p>}
      </div>
    );
  }
  return (
    <>
      <div className="pptx-header-bar" aria-hidden="true" />
      <h2 className="pptx-heading">{renderInline(slide.Title || "")}</h2>
      {layout === "split" && (
        <div className="pptx-split">
          {(slide.Columns ?? []).map((col, i) => {
            const colImg = imageDataSrc(col.ImageData, col.ImageExt);
            return (
              <div key={`${i}-${col.Header ?? ""}`} className={`pptx-card pptx-col${(col.Items?.length ?? 0) >= 5 ? " is-dense" : ""}`}>
                {col.Header && <h3>{renderInline(col.Header)}</h3>}
                {col.Items && col.Items.length > 0 && <SlideBullets items={col.Items} />}
                {colImg && <div className="pptx-img-frame"><img className="pptx-img" src={colImg} alt={col.ImageAlt || col.Header || ""} /></div>}
              </div>
            );
          })}
        </div>
      )}
      {layout === "metrics" && (
        <div className="pptx-metrics" style={{ gridTemplateColumns: `repeat(${Math.min(Math.max(slide.Metrics?.length ?? 1, 1), 4)}, minmax(0, 1fr))` }}>
          {(slide.Metrics ?? []).map((m, i) => (
            <div key={`${i}-${m.Value ?? ""}`} className="pptx-card pptx-metric">
              <div className="pptx-metric-val">{m.Value}</div>
              <div className="pptx-metric-lbl">{renderInline(m.Label || "")}</div>
              {m.Delta && <span className={`pptx-delta${m.Positive === false ? " is-neg" : ""}`}>{m.Delta}</span>}
            </div>
          ))}
        </div>
      )}
      {layout === "quote" && (
        <div className="pptx-card pptx-quote">
          <div className="pptx-quote-glyph" aria-hidden="true">“</div>
          <p className="pptx-quote-text">{renderInline(slide.QuoteText || "")}</p>
          {slide.QuoteAuthor && <p className="pptx-quote-author">— {slide.QuoteAuthor}</p>}
        </div>
      )}
      {layout === "timeline" && (
        <div className="pptx-timeline" style={{ gridTemplateColumns: `repeat(${Math.max(slide.Steps?.length ?? 1, 1)}, minmax(0, 1fr))` }}>
          {(slide.Steps ?? []).map((st, i) => (
            <div key={`${i}-${st.Title ?? ""}`} className="pptx-step-col">
              <div className="pptx-step-badge">{st.Number ?? i + 1}</div>
              <div className="pptx-card pptx-step-card">
                <h3>{renderInline(st.Title || "")}</h3>
                {st.Detail && <p>{renderInline(st.Detail)}</p>}
              </div>
            </div>
          ))}
        </div>
      )}
      {layout !== "split" && layout !== "metrics" && layout !== "quote" && layout !== "timeline" && (() => {
        const imgSrc = imageDataSrc(slide.ImageData, slide.ImageExt);
        const hasBullets = !!slide.Bullets && slide.Bullets.length > 0;
        return (
          <div className={`pptx-card pptx-content${(slide.Bullets?.length ?? 0) >= 6 ? " is-dense" : ""}${imgSrc && hasBullets ? " has-img" : ""}`}>
            {hasBullets && <SlideBullets items={slide.Bullets!} />}
            {imgSrc && <div className="pptx-img-frame"><img className="pptx-img" src={imgSrc} alt={slide.ImageAlt || slide.Title || ""} /></div>}
          </div>
        );
      })()}
    </>
  );
}

/** Interactive preview of a PowerPoint deck parsed by `FileService.ReadPreview`. */
export function PptxView({ json, name, onOpenExternal }: { json: string; name: string; onOpenExternal?: () => void }) {
  const parsed = useMemo<{ deck?: PptxDeck; error?: string }>(() => {
    try {
      const value = JSON.parse(json) as PptxDeck;
      if (!value || !Array.isArray(value.Slides) || value.Slides.length === 0) {
        return { error: t("desktop.files.pptx_empty") };
      }
      return { deck: value };
    } catch (e) {
      return { error: String(e instanceof Error ? e.message : e) };
    }
  }, [json]);

  const [index, setIndex] = useState(0);
  const [showNotes, setShowNotes] = useState(false);
  const [showGrid, setShowGrid] = useState(false);

  if (parsed.error || !parsed.deck) {
    return <p className="editor-note error-text">{t("desktop.files.pptx_failed", { error: parsed.error ?? "" })}</p>;
  }

  const deck = parsed.deck;
  const slides = deck.Slides ?? [];
  const safeIndex = Math.min(Math.max(index, 0), slides.length - 1);
  const slide = slides[safeIndex];
  const layout = (slide.Layout || "content").toLowerCase();
  const ratio = deck.AspectRatio === "4:3" ? "4 / 3" : "16 / 9";
  const themeVars = {
    "--pptx-primary": deck.Theme?.primary_color || undefined,
    "--pptx-secondary": deck.Theme?.secondary_color || undefined,
    "--pptx-accent": deck.Theme?.accent_color || undefined,
    "--pptx-bg": deck.Theme?.background_color || undefined,
    "--pptx-surface": deck.Theme?.surface_color || undefined,
    "--pptx-border": deck.Theme?.border_color || undefined,
    "--pptx-code-bg": deck.Theme?.code_bg_color || undefined,
    "--pptx-text": deck.Theme?.text_color || undefined,
    "--pptx-muted": deck.Theme?.text_muted_color || undefined,
    "--pptx-glow-a": deck.Theme?.glow_a_color || undefined,
    "--pptx-glow-b": deck.Theme?.glow_b_color || undefined,
    "--pptx-glow-c": deck.Theme?.glow_c_color || undefined,
  } as React.CSSProperties;

  const go = (next: number) => setIndex(Math.min(Math.max(next, 0), slides.length - 1));
  const onKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (e.key === "ArrowRight" || e.key === "ArrowDown" || e.key === " ") {
      e.preventDefault();
      go(safeIndex + 1);
    } else if (e.key === "ArrowLeft" || e.key === "ArrowUp") {
      e.preventDefault();
      go(safeIndex - 1);
    } else if (e.key === "Home") {
      e.preventDefault();
      go(0);
    } else if (e.key === "End") {
      e.preventDefault();
      go(slides.length - 1);
    }
  };

  return (
    <div className={`preview preview-pptx${deck.Theme?.dark_mode ? " is-dark" : " is-light"}`} style={themeVars} tabIndex={0} onKeyDown={onKeyDown} aria-label={name}>
      <div className="pptx-stage-wrap">
        {showGrid ? (
          <div className="pptx-grid" role="list" aria-label={t("desktop.files.pptx_overview")}>
            {slides.map((s, i) => (
              <button key={`${i}-${s.Title ?? ""}`} type="button" className={`pptx-thumb${i === safeIndex ? " is-current" : ""}`} onClick={() => { setIndex(i); setShowGrid(false); }}>
                <span className="pptx-thumb-num">{t("desktop.files.pptx_slide_label", { n: i + 1 })}</span>
                <span className="pptx-thumb-title">{s.Title || s.Subhead || name}</span>
              </button>
            ))}
          </div>
        ) : (
          <div className={`pptx-stage layout-${layout}`} style={{ aspectRatio: ratio }}>
            <SlideBody slide={slide} deck={deck} />
            {layout !== "title" && layout !== "section" && (
              <div className="pptx-slide-footer">
                <strong>{deck.Title || name}</strong>
                <span>{`${String(safeIndex + 1).padStart(2, "0")} / ${String(slides.length).padStart(2, "0")}`}</span>
              </div>
            )}
          </div>
        )}
        {showNotes && !showGrid && (
          <div className="pptx-notes" role="region" aria-label={t("desktop.files.pptx_notes")}>
            <strong>{t("desktop.files.pptx_notes")}</strong>
            <p>{slide.SpeakerNotes || t("desktop.files.pptx_no_notes")}</p>
          </div>
        )}
      </div>
      <div className="pptx-toolbar">
        <div className="row" style={{ gap: 4 }}>
          <IconButton icon={mdiChevronLeft} label={t("desktop.files.pptx_prev")} disabled={safeIndex === 0} onClick={() => go(safeIndex - 1)} />
          <span className="t-body-sm muted pptx-counter">{`${safeIndex + 1} / ${slides.length}`}</span>
          <IconButton icon={mdiChevronRight} label={t("desktop.files.pptx_next")} disabled={safeIndex >= slides.length - 1} onClick={() => go(safeIndex + 1)} />
        </div>
        <div className="row" style={{ gap: 6 }}>
          <Button small icon={mdiViewGridOutline} onClick={() => setShowGrid((g) => !g)}>
            {t("desktop.files.pptx_overview")}
          </Button>
          <Button small icon={mdiCommentTextOutline} onClick={() => setShowNotes((n) => !n)}>
            {t("desktop.files.pptx_notes")}
          </Button>
          {onOpenExternal && (
            <Button small icon={mdiOpenInNew} onClick={onOpenExternal}>
              {t("desktop.files.open_viewer")}
            </Button>
          )}
        </div>
      </div>
    </div>
  );
}
