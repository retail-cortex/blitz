// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

const htmlDeckStyles = `
:root {
  --slide-width: 1920px;
  --slide-height: 1080px;
  --brand-font-h: %s, "Google Sans", "Inter", "SF Pro Display", -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  --brand-font-b: %s, "Google Sans Text", "Inter", -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  --brand-mono: "Google Sans Mono", "SF Mono", ui-monospace, Menlo, Consolas, monospace;
}

/* Base theme tokens from deck BrandTheme */
:root[data-theme="deck"] {
  --brand-primary: %s;
  --brand-secondary: %s;
  --brand-accent: %s;
  --brand-on-primary: %s;
  --brand-bg: %s;
  --brand-surface: %s;
  --brand-border: %s;
  --brand-text: %s;
  --brand-muted: %s;
  --brand-code-bg: %s;
  --brand-code-fg: %s;
  --glow-a: %s;
  --glow-b: %s;
  --glow-c: %s;
  --glass-edge: inset 0 1px 0 %s;
  --card-shadow: %s;
  --backdrop-grad:
    radial-gradient(65%% 60%% at 8%% 0%%, var(--glow-a) 0%%, transparent 62%%),
    radial-gradient(58%% 52%% at 96%% 16%%, var(--glow-b) 0%%, transparent 60%%),
    radial-gradient(62%% 55%% at 42%% 108%%, var(--glow-c) 0%%, transparent 62%%),
    var(--brand-bg);
}

/* Blitz Light (m3.css + glass.css) */
:root[data-theme="light"] {
  --brand-primary: #0B57D0;
  --brand-secondary: #00838F;
  --brand-accent: #1A73E8;
  --brand-on-primary: #FFFFFF;
  --brand-bg: #E3E8F1;
  --brand-surface: rgba(255, 255, 255, 0.84);
  --brand-border: rgba(110, 122, 145, 0.28);
  --brand-text: #1F1F1F;
  --brand-muted: #444746;
  --brand-code-bg: rgba(240, 244, 249, 0.95);
  --brand-code-fg: #0B57D0;
  --glow-a: #BCD2FB;
  --glow-b: #DDD0FB;
  --glow-c: #C2E6D4;
  --glass-edge: inset 0 1px 0 rgba(255, 255, 255, 0.8);
  --card-shadow: 0 10px 34px rgba(31, 38, 70, 0.12), 0 1px 3px rgba(31, 38, 70, 0.08);
  --backdrop-grad:
    radial-gradient(65%% 60%% at 8%% 0%%, #BCD2FB 0%%, transparent 62%%),
    radial-gradient(58%% 52%% at 96%% 16%%, #DDD0FB 0%%, transparent 60%%),
    radial-gradient(62%% 55%% at 42%% 108%%, #C2E6D4 0%%, transparent 62%%),
    #E3E8F1;
}

/* Blitz Dark (m3.css + glass.css) */
:root[data-theme="dark"] {
  --brand-primary: #A8C7FA;
  --brand-secondary: #6DD58C;
  --brand-accent: #7FCFFF;
  --brand-on-primary: #062E6F;
  --brand-bg: #0B0E15;
  --brand-surface: rgba(24, 28, 38, 0.68);
  --brand-border: rgba(255, 255, 255, 0.11);
  --brand-text: #E3E3E3;
  --brand-muted: #A8B0BA;
  --brand-code-bg: rgba(34, 40, 54, 0.92);
  --brand-code-fg: #7FCFFF;
  --glow-a: #1B2D5E;
  --glow-b: #33205A;
  --glow-c: #0F3A36;
  --glass-edge: inset 0 1px 0 rgba(255, 255, 255, 0.08);
  --card-shadow: 0 14px 40px rgba(0, 0, 0, 0.42), 0 1px 2px rgba(0, 0, 0, 0.35);
  --backdrop-grad:
    radial-gradient(65%% 60%% at 8%% 0%%, #1B2D5E 0%%, transparent 62%%),
    radial-gradient(58%% 52%% at 96%% 16%%, #33205A 0%%, transparent 60%%),
    radial-gradient(62%% 55%% at 42%% 108%%, #0F3A36 0%%, transparent 62%%),
    #0B0E15;
}

* { box-sizing: border-box; margin: 0; padding: 0; }
body {
  background: #06080D;
  color: var(--brand-text);
  font-family: var(--brand-font-b);
  overflow: hidden;
  height: 100vh;
  width: 100vw;
  display: flex;
  align-items: center;
  justify-content: center;
  user-select: none;
  -webkit-font-smoothing: antialiased;
  transition: background 0.28s ease;
}
:root[data-theme="light"] body { background: #CFD8E6; }

#deck-container {
  position: relative;
  width: var(--slide-width);
  height: var(--slide-height);
  background: var(--backdrop-grad);
  box-shadow: 0 32px 80px rgba(0, 0, 0, 0.65);
  overflow: hidden;
  border-radius: 16px;
  border: 1px solid var(--brand-border);
  transform-origin: center center;
}

/* Signature Blitz top gradient hairline */
#deck-container::before {
  content: "";
  position: absolute;
  top: 0; left: 0; right: 0;
  height: 6px;
  background: linear-gradient(90deg, var(--brand-primary), var(--brand-accent), var(--brand-secondary));
  z-index: 60;
}

.slide {
  position: absolute;
  inset: 0;
  padding: 72px 112px 92px;
  display: flex;
  flex-direction: column;
  justify-content: flex-start;
  background: var(--backdrop-grad);
  visibility: hidden;
  opacity: 0;
  pointer-events: none;
  transition: opacity 0.32s cubic-bezier(0.16, 1, 0.3, 1), transform 0.32s cubic-bezier(0.16, 1, 0.3, 1);
  transform: translateY(10px);
}
.slide.active { visibility: visible; opacity: 1; pointer-events: auto; transform: translateY(0); }

.slide.active .header-bar,
.slide.active h1 { animation: slideReveal 0.38s cubic-bezier(0.16, 1, 0.3, 1) forwards; }
.slide.active .split-card:nth-child(1),
.slide.active .metric-card:nth-child(1),
.slide.active .timeline-step:nth-child(1) { animation: slideReveal 0.42s 0.06s cubic-bezier(0.16, 1, 0.3, 1) both; }
.slide.active .split-card:nth-child(2),
.slide.active .metric-card:nth-child(2),
.slide.active .timeline-step:nth-child(2) { animation: slideReveal 0.42s 0.12s cubic-bezier(0.16, 1, 0.3, 1) both; }
.slide.active .metric-card:nth-child(3),
.slide.active .timeline-step:nth-child(3) { animation: slideReveal 0.42s 0.18s cubic-bezier(0.16, 1, 0.3, 1) both; }
.slide.active .metric-card:nth-child(4),
.slide.active .timeline-step:nth-child(4) { animation: slideReveal 0.42s 0.24s cubic-bezier(0.16, 1, 0.3, 1) both; }
.slide.active .timeline-step:nth-child(5) { animation: slideReveal 0.42s 0.30s cubic-bezier(0.16, 1, 0.3, 1) both; }

@keyframes slideReveal {
  from { opacity: 0; transform: translateY(14px); }
  to { opacity: 1; transform: translateY(0); }
}

@media (prefers-reduced-motion: reduce) {
  .slide, .slide * { animation: none !important; transition: none !important; }
}

.header-bar {
  width: 96px;
  height: 7px;
  border-radius: 999px;
  background: linear-gradient(90deg, var(--brand-primary), var(--brand-secondary));
  margin-bottom: 18px;
}

h1 {
  font-family: var(--brand-font-h);
  font-size: 3.15rem;
  font-weight: 700;
  color: var(--brand-primary);
  line-height: 1.12;
  margin-bottom: 30px;
  letter-spacing: -0.025em;
  text-wrap: balance;
}
h2 {
  font-family: var(--brand-font-h);
  font-size: 1.9rem;
  font-weight: 500;
  color: var(--brand-muted);
  line-height: 1.3;
}
p, li {
  font-size: 1.52rem;
  line-height: 1.55;
  color: var(--brand-text);
}
li strong {
  color: var(--brand-primary);
  font-weight: 600;
}
code.inline-code {
  font-family: var(--brand-mono);
  font-size: 0.85em;
  background: var(--brand-code-bg);
  color: var(--brand-code-fg);
  border: 1px solid var(--brand-border);
  border-radius: 7px;
  padding: 2px 8px;
  white-space: normal;
  overflow-wrap: anywhere;
  word-break: break-word;
}

ul {
  list-style: none;
  margin-top: 12px;
  display: flex;
  flex-direction: column;
  gap: 20px;
}
ul li {
  position: relative;
  padding-left: 30px;
}
ul li::before {
  content: "";
  position: absolute;
  left: 0;
  top: 0.62em;
  width: 11px;
  height: 11px;
  border-radius: 50%%;
  background: linear-gradient(135deg, var(--brand-primary), var(--brand-secondary));
}

.glass-card {
  position: relative;
  background: var(--brand-surface);
  border: 1px solid var(--brand-border);
  border-radius: 22px;
  box-shadow: var(--card-shadow), var(--glass-edge);
  backdrop-filter: blur(24px) saturate(170%%);
  -webkit-backdrop-filter: blur(24px) saturate(170%%);
  overflow: hidden;
}
.glass-card::before {
  content: "";
  position: absolute;
  top: 0; left: 0; right: 0;
  height: 4px;
  background: linear-gradient(90deg, var(--brand-primary), var(--brand-accent));
}

/* Title Slide */
.slide.layout-title {
  justify-content: center;
  align-items: center;
  text-align: center;
  padding: 88px 140px;
}
.title-hero {
  width: 100%%;
  max-width: 1580px;
  padding: 88px 110px;
}
.title-kicker {
  display: inline-flex;
  align-items: center;
  gap: 12px;
  padding: 10px 24px;
  border-radius: 999px;
  background: linear-gradient(135deg, var(--brand-primary), var(--brand-secondary));
  color: var(--brand-on-primary);
  font-size: 1.05rem;
  font-weight: 700;
  letter-spacing: 0.08em;
  text-transform: uppercase;
  margin-bottom: 36px;
}
.slide.layout-title h1 {
  font-size: 4.9rem;
  margin-bottom: 26px;
  background: linear-gradient(135deg, var(--brand-primary) 0%%, var(--brand-accent) 52%%, var(--brand-secondary) 100%%);
  -webkit-background-clip: text;
  background-clip: text;
  -webkit-text-fill-color: transparent;
}
.slide.layout-title .subtitle {
  font-size: 2.15rem;
  color: var(--brand-text);
  opacity: 0.88;
  max-width: 1200px;
  margin: 0 auto 44px;
  line-height: 1.4;
}
.slide.layout-title .meta {
  font-size: 1.25rem;
  font-weight: 600;
  color: var(--brand-muted);
  letter-spacing: 0.02em;
}

/* Section Slide */
.slide.layout-section {
  justify-content: center;
  align-items: center;
  text-align: center;
  background: linear-gradient(135deg, var(--brand-primary) 0%%, var(--brand-secondary) 100%%);
}
.slide.layout-section h1 { color: var(--brand-on-primary); font-size: 4.6rem; margin-bottom: 18px; }
.slide.layout-section h2 { color: var(--brand-on-primary); opacity: 0.88; font-size: 2.2rem; }

/* Split Layout */
.split-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 44px;
  flex: 1;
  min-height: 0;
}
.split-card { padding: 44px 48px; display: flex; flex-direction: column; min-width: 0; min-height: 0; overflow-wrap: break-word; }
.split-card:nth-child(2)::before { background: linear-gradient(90deg, var(--brand-secondary), var(--brand-accent)); }
.split-card h3 {
  font-family: var(--brand-font-h);
  font-size: 1.85rem;
  font-weight: 700;
  color: var(--brand-primary);
  padding-bottom: 18px;
  margin-bottom: 18px;
  border-bottom: 1px solid var(--brand-border);
  text-wrap: balance;
}
.split-card:nth-child(2) h3 { color: var(--brand-secondary); }
.split-card.is-dense { padding: 34px 40px; }
.split-card.is-dense ul { gap: 12px; }
.split-card.is-dense li { font-size: 1.28rem; line-height: 1.42; }
.split-card.split-card-with-img { padding: 32px 40px; gap: 16px; }
.split-card.split-card-with-img h3 { font-size: 1.65rem; padding-bottom: 12px; margin-bottom: 4px; flex-shrink: 0; }
.split-card.split-card-with-img ul { flex: 0 1 auto; min-height: 0; overflow: hidden; margin-top: 4px; gap: 10px; }
.split-card.split-card-with-img li { font-size: 1.24rem; line-height: 1.4; }
.split-card.split-card-with-img .slide-img-frame { flex: 1 1 0; min-height: 0; max-height: 300px; height: auto; margin-top: 4px; }
.split-card.split-card-img { padding: 32px; justify-content: center; }
.split-card.split-card-img h3 { margin-bottom: 16px; flex-shrink: 0; }
.split-card.split-card-img .slide-img-frame { flex: 1 1 0; min-height: 0; margin-top: 0; }

/* Content Slide */
.content-card { padding: 52px 64px; flex: 1; min-height: 0; display: flex; flex-direction: column; }
.content-card.content-with-img { display: grid; grid-template-columns: 1.08fr 0.92fr; gap: 48px; align-items: center; }
.content-card ul { gap: 26px; }
.content-card li { font-size: 1.72rem; }
.content-card.is-dense li { font-size: 1.48rem; }

/* Embedded Slide Images */
.title-with-img { display: grid; grid-template-columns: 1.12fr 0.88fr; gap: 56px; align-items: center; text-align: left; }
.title-with-img .subtitle { margin: 0 0 32px; }
.slide-img-frame {
  flex: 1 1 0;
  min-height: 0;
  width: 100%%;
  height: auto;
  display: flex;
  align-items: center;
  justify-content: center;
  margin-top: 12px;
  overflow: hidden;
}
.title-with-img .slide-img-frame,
.content-with-img .slide-img-frame { height: 100%%; margin-top: 0; }
.slide-img {
  max-width: 100%%;
  max-height: 100%%;
  width: auto;
  height: auto;
  object-fit: contain;
  border-radius: 16px;
  border: 1px solid var(--brand-border);
  box-shadow: var(--card-shadow);
}

/* Metrics Layout */
.metrics-grid {
  display: grid;
  grid-template-columns: repeat(var(--metric-cols, 4), minmax(0, 1fr));
  gap: 32px;
  flex: 1;
  align-items: center;
}
.metric-card { padding: 64px 28px; text-align: center; min-width: 0; }
.metric-card:nth-child(2)::before { background: linear-gradient(90deg, var(--brand-accent), var(--brand-secondary)); }
.metric-card:nth-child(3)::before { background: linear-gradient(90deg, var(--brand-secondary), var(--brand-primary)); }
.metric-val {
  font-family: var(--brand-font-h);
  font-size: 5rem;
  font-weight: 800;
  letter-spacing: -0.03em;
  background: linear-gradient(135deg, var(--brand-primary), var(--brand-secondary));
  -webkit-background-clip: text;
  background-clip: text;
  -webkit-text-fill-color: transparent;
  line-height: 1.05;
  margin-bottom: 18px;
}
.metric-lbl { font-size: 1.55rem; color: var(--brand-text); font-weight: 600; }
.metric-delta {
  font-size: 1.2rem;
  font-weight: 600;
  margin-top: 20px;
  display: inline-block;
  padding: 8px 18px;
  border-radius: 999px;
}
.metric-delta.pos { color: #0D652D; background: #E6F4EA; }
.metric-delta.neg { color: #A50E0E; background: #FCE8E6; }
:root[data-theme="dark"] .metric-delta.pos { color: #6DD58C; background: rgba(109, 213, 140, 0.16); }
:root[data-theme="dark"] .metric-delta.neg { color: #F2B8B5; background: rgba(242, 184, 181, 0.16); }

/* Quote Layout */
.quote-box {
  padding: 72px 84px 68px 104px;
  margin: auto 0;
}
.quote-box::before {
  top: 40px; bottom: 40px; left: 0; right: auto;
  width: 10px; height: auto;
  border-radius: 0 999px 999px 0;
  background: linear-gradient(180deg, var(--brand-primary), var(--brand-secondary));
}
.quote-glyph {
  font-family: Georgia, serif;
  font-size: 7.5rem;
  line-height: 0.6;
  color: var(--brand-accent);
  opacity: 0.6;
  margin-bottom: 12px;
}
.quote-text {
  font-family: var(--brand-font-h);
  font-size: 2.55rem;
  line-height: 1.38;
  color: var(--brand-text);
  margin-bottom: 36px;
}
.quote-author { font-size: 1.55rem; font-weight: 700; color: var(--brand-primary); }

/* Timeline Layout: track mathematically locked to badge vertical center (34px) */
.timeline-wrap { position: relative; flex: 1; display: flex; flex-direction: column; justify-content: center; }
.timeline-track {
  position: absolute;
  top: 32px;
  left: calc(100%% / (var(--step-cols, 4) * 2));
  right: calc(100%% / (var(--step-cols, 4) * 2));
  height: 5px;
  border-radius: 999px;
  background: linear-gradient(90deg, var(--brand-primary), var(--brand-accent), var(--brand-secondary));
  z-index: 1;
}
.timeline-inner { position: relative; width: 100%%; }
.timeline-grid {
  display: grid;
  grid-template-columns: repeat(var(--step-cols, 4), minmax(0, 1fr));
  gap: 24px;
  position: relative;
  z-index: 2;
}
.timeline-col { display: flex; flex-direction: column; align-items: center; min-width: 0; }
.step-num-badge {
  width: 68px;
  height: 68px;
  background: linear-gradient(135deg, var(--brand-primary), var(--brand-secondary));
  color: var(--brand-on-primary);
  border-radius: 50%%;
  display: flex;
  align-items: center;
  justify-content: center;
  font-weight: 800;
  font-size: 1.6rem;
  margin-bottom: 30px;
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.22);
  border: 4px solid var(--brand-bg);
}
.timeline-step {
  width: 100%%;
  flex: 1;
  padding: 36px 24px;
  text-align: center;
  min-width: 0;
}
.timeline-step h3 { font-size: 1.45rem; font-weight: 700; color: var(--brand-primary); margin-bottom: 14px; text-wrap: balance; }
.timeline-step p { font-size: 1.16rem; color: var(--brand-muted); line-height: 1.5; }

/* Slide Footer Chrome */
.slide-footer {
  position: absolute;
  left: 112px;
  right: 112px;
  bottom: 28px;
  padding-top: 14px;
  border-top: 1px solid var(--brand-border);
  display: flex;
  justify-content: space-between;
  align-items: center;
  font-size: 1.05rem;
  color: var(--brand-muted);
}
.slide-footer strong { color: var(--brand-text); opacity: 0.85; font-weight: 600; }

/* HUD & Progress */
#progress {
  position: absolute;
  bottom: 0; left: 0;
  height: 5px;
  background: linear-gradient(90deg, var(--brand-primary), var(--brand-accent), var(--brand-secondary));
  transition: width 0.3s ease;
  z-index: 100;
}
#hud {
  position: fixed;
  bottom: 16px;
  right: 20px;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 14px;
  border-radius: 999px;
  background: var(--brand-surface);
  border: 1px solid var(--brand-border);
  box-shadow: var(--card-shadow), var(--glass-edge);
  backdrop-filter: blur(20px);
  -webkit-backdrop-filter: blur(20px);
  color: var(--brand-muted);
  font-size: 12px;
  z-index: 900;
  opacity: 0.72;
  transition: opacity 0.2s;
}
#hud:hover { opacity: 1; }
#hud button {
  border: 1px solid var(--brand-border);
  background: transparent;
  color: var(--brand-text);
  font-size: 12px;
  font-weight: 600;
  border-radius: 999px;
  padding: 3px 10px;
  cursor: pointer;
}
#hud button:hover { border-color: var(--brand-primary); color: var(--brand-primary); }

#edit-badge {
  display: none;
  position: fixed;
  top: 16px; left: 16px;
  background: #F0BF48;
  color: #251A00;
  font-weight: 700;
  padding: 8px 16px;
  border-radius: 999px;
  box-shadow: 0 4px 14px rgba(0,0,0,0.3);
  z-index: 10000;
}
body.edit-mode #edit-badge { display: block; }
body.edit-mode [contenteditable="true"] { outline: 2px dashed #F0BF48; }

/* Presenter Mode */
#presenter-modal {
  display: none;
  position: fixed;
  inset: 0;
  background: #0B0E15;
  color: #E3E3E3;
  z-index: 9999;
  padding: 28px;
  grid-template-columns: 2fr 1fr;
  grid-template-rows: auto 1fr;
  gap: 24px;
}
#presenter-modal.active { display: grid; }
.pres-header { grid-column: 1 / -1; display: flex; justify-content: space-between; align-items: center; border-bottom: 1px solid rgba(255,255,255,0.12); padding-bottom: 12px; }
.pres-timer { font-size: 1.5rem; font-family: var(--brand-mono); color: #6DD58C; }
.pres-preview { position: relative; background: #06080D; border-radius: 14px; border: 1px solid rgba(255,255,255,0.12); overflow: hidden; display: flex; align-items: center; justify-content: center; }
.pres-preview .pres-stage { width: 1920px; height: 1080px; transform-origin: center center; pointer-events: none; position: relative; }
.pres-notes { background: rgba(24,28,38,0.85); border: 1px solid rgba(255,255,255,0.12); border-radius: 14px; padding: 24px; font-size: 1.2rem; line-height: 1.65; overflow-y: auto; }

/* Grid Overview */
#grid-modal {
  display: none;
  position: fixed;
  inset: 0;
  background: rgba(11, 14, 21, 0.94);
  backdrop-filter: blur(20px);
  z-index: 9998;
  padding: 40px;
  overflow-y: auto;
}
#grid-modal.active { display: grid; grid-template-columns: repeat(auto-fill, minmax(290px, 1fr)); gap: 20px; align-content: start; }
.grid-thumb {
  background: var(--brand-surface);
  border: 1px solid var(--brand-border);
  border-radius: 12px;
  aspect-ratio: 16 / 9;
  padding: 20px;
  cursor: pointer;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  transition: transform 0.18s, border-color 0.18s;
}
.grid-thumb:hover { transform: translateY(-3px); border-color: var(--brand-primary); }
.grid-thumb.is-current { border: 2px solid var(--brand-primary); }
.grid-thumb h4 { font-size: 0.85rem; text-transform: uppercase; letter-spacing: 0.06em; color: var(--brand-muted); }
.grid-thumb p { font-size: 1.05rem; font-weight: 600; color: var(--brand-text); }

@media print {
  body { background: transparent; overflow: visible; }
  #deck-container { box-shadow: none; border: none; width: 100%%; height: auto; border-radius: 0; transform: none !important; }
  .slide { position: relative; display: flex !important; visibility: visible !important; opacity: 1 !important; page-break-after: always; height: 100vh; transform: none !important; }
  #hud, #progress, #presenter-modal, #grid-modal, #edit-badge { display: none !important; }
}
`

const htmlDeckScript = `
(function() {
  const root = document.documentElement;
  const slides = Array.from(document.querySelectorAll('.slide'));
  const total = slides.length;
  const notes = %s;
  const defaultDark = %t;
  let current = 0;
  let startTime = Date.now();
  let timerInterval = null;

  function renderPresenterPreview() {
    const box = document.getElementById('pres-preview');
    if (!box || !document.getElementById('presenter-modal').classList.contains('active')) return;
    box.innerHTML = '';
    const stage = document.createElement('div');
    stage.className = 'pres-stage';
    const clone = slides[current].cloneNode(true);
    clone.classList.add('active');
    stage.appendChild(clone);
    const sx = (box.clientWidth - 20) / 1920;
    const sy = (box.clientHeight - 20) / 1080;
    stage.style.transform = 'scale(' + Math.max(0.1, Math.min(sx, sy)) + ')';
    box.appendChild(stage);
  }

  function updateSlide(index) {
    current = Math.max(0, Math.min(total - 1, index));
    slides.forEach((s, i) => s.classList.toggle('active', i === current));
    document.getElementById('hud-index').textContent = current + 1;
    document.getElementById('progress').style.width = ((current + 1) / total * 100) + '%%';
    const presCur = document.getElementById('pres-cur');
    if (presCur) presCur.textContent = current + 1;
    const notesBox = document.getElementById('pres-notes-text');
    if (notesBox) {
      const txt = notes[current];
      notesBox.textContent = '';
      if (txt) {
        txt.split('\n').forEach((line, i) => {
          if (i > 0) notesBox.appendChild(document.createElement('br'));
          notesBox.appendChild(document.createTextNode(line));
        });
      } else {
        const em = document.createElement('em');
        em.textContent = 'No speaker notes for this slide.';
        notesBox.appendChild(em);
      }
    }
    renderPresenterPreview();
  }

  function toggleTheme() {
    const cur = root.dataset.theme;
    if (cur === 'dark') root.dataset.theme = 'light';
    else if (cur === 'light') root.dataset.theme = 'dark';
    else root.dataset.theme = defaultDark ? 'light' : 'dark';
  }

  function toggleEditMode() {
    const isEdit = document.body.classList.toggle('edit-mode');
    document.querySelectorAll('.slide h1, .slide h2, .slide h3, .slide p, .slide li, .slide .metric-val, .slide .metric-lbl, .slide .subtitle').forEach(el => {
      el.contentEditable = isEdit ? 'true' : 'false';
    });
  }

  function togglePresenter() {
    const p = document.getElementById('presenter-modal');
    p.classList.toggle('active');
    if (p.classList.contains('active')) {
      renderPresenterPreview();
      if (!timerInterval) {
        startTime = Date.now();
        timerInterval = setInterval(() => {
          const sec = Math.floor((Date.now() - startTime) / 1000);
          const h = String(Math.floor(sec / 3600)).padStart(2, '0');
          const m = String(Math.floor((sec %% 3600) / 60)).padStart(2, '0');
          const s = String(sec %% 60).padStart(2, '0');
          document.getElementById('timer').textContent = h + ':' + m + ':' + s;
        }, 1000);
      }
    }
  }

  function toggleGrid() {
    const g = document.getElementById('grid-modal');
    g.classList.toggle('active');
    if (!g.classList.contains('active')) return;
    g.innerHTML = '';
    slides.forEach((s, i) => {
      const thumb = document.createElement('div');
      thumb.className = 'grid-thumb' + (i === current ? ' is-current' : '');
      const h = s.querySelector('h1, h2');
      const label = document.createElement('h4');
      label.textContent = 'Slide ' + String(i + 1).padStart(2, '0');
      const titleEl = document.createElement('p');
      titleEl.textContent = h ? h.textContent : '';
      thumb.appendChild(label);
      thumb.appendChild(titleEl);
      thumb.addEventListener('click', () => {
        g.classList.remove('active');
        updateSlide(i);
      });
      g.appendChild(thumb);
    });
  }

  window.addEventListener('keydown', (e) => {
    if (document.body.classList.contains('edit-mode') && e.key !== 'Escape' && e.key !== 'e' && e.key !== 'E') return;
    switch (e.key) {
      case 'ArrowRight': case 'ArrowDown': case ' ': case 'PageDown': e.preventDefault(); updateSlide(current + 1); break;
      case 'ArrowLeft': case 'ArrowUp': case 'PageUp': case 'Backspace': e.preventDefault(); updateSlide(current - 1); break;
      case 'Home': e.preventDefault(); updateSlide(0); break;
      case 'End': e.preventDefault(); updateSlide(total - 1); break;
      case 'f': case 'F':
        if (!document.fullscreenElement) document.documentElement.requestFullscreen();
        else document.exitFullscreen();
        break;
      case 'p': case 'P': togglePresenter(); break;
      case 'o': case 'O': case 'Escape': toggleGrid(); break;
      case 'e': case 'E': toggleEditMode(); break;
      case 't': case 'T': toggleTheme(); break;
    }
  });

  document.getElementById('btn-prev')?.addEventListener('click', (e) => { e.stopPropagation(); updateSlide(current - 1); });
  document.getElementById('btn-next')?.addEventListener('click', (e) => { e.stopPropagation(); updateSlide(current + 1); });
  document.getElementById('btn-theme')?.addEventListener('click', (e) => { e.stopPropagation(); toggleTheme(); });
  document.getElementById('btn-grid')?.addEventListener('click', (e) => { e.stopPropagation(); toggleGrid(); });
  document.getElementById('btn-notes')?.addEventListener('click', (e) => { e.stopPropagation(); togglePresenter(); });

  document.getElementById('deck-container').addEventListener('click', (e) => {
    if (document.body.classList.contains('edit-mode')) return;
    if (e.clientX > window.innerWidth / 2) updateSlide(current + 1);
    else updateSlide(current - 1);
  });

  function resizeFit() {
    const el = document.getElementById('deck-container');
    const sx = (window.innerWidth - 36) / 1920;
    const sy = (window.innerHeight - 36) / 1080;
    el.style.transform = 'scale(' + Math.min(sx, sy, 1) + ')';
    renderPresenterPreview();
  }
  window.addEventListener('resize', resizeFit);
  resizeFit();
  updateSlide(0);
})();
`
