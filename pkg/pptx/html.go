// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"cmp"
	"fmt"
	"html"
	"strings"
)

// RenderHTML produces a self-contained, responsive 16:9 HTML slide deck
// with presenter view, overview grid, offline CSS, and keyboard shortcuts.
func RenderHTML(deck *SlideDeck) ([]byte, error) {
	if len(deck.Slides) == 0 {
		return nil, fmt.Errorf("cannot render empty slide deck")
	}

	theme := deck.Theme
	title := html.EscapeString(cmp.Or(deck.Title, "Presentation"))

	var slidesHTML strings.Builder
	for i, s := range deck.Slides {
		slidesHTML.WriteString(renderSingleSlideHTML(s, deck, i == 0))
	}

	// Notes JSON map for presenter view
	var notesJSON strings.Builder
	notesJSON.WriteString("{")
	for i, s := range deck.Slides {
		if i > 0 {
			notesJSON.WriteString(",")
		}
		escaped := strings.ReplaceAll(s.SpeakerNotes, "\\", "\\\\")
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		escaped = strings.ReplaceAll(escaped, "\n", "\\n")
		escaped = strings.ReplaceAll(escaped, "\r", "")
		fmt.Fprintf(&notesJSON, `"%d":"%s"`, i, escaped)
	}
	notesJSON.WriteString("}")

	out := fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>%s</title>
<style>
:root {
  --brand-primary: %s;
  --brand-secondary: %s;
  --brand-accent: %s;
  --brand-bg: %s;
  --brand-surface: %s;
  --brand-text: %s;
  --brand-muted: %s;
  --brand-font-h: %s, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  --brand-font-b: %s, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  --slide-width: 1920px;
  --slide-height: 1080px;
}

body.theme-alt {
  --brand-bg: #0F172A;
  --brand-surface: #1E293B;
  --brand-text: #F8FAFC;
  --brand-muted: #94A3B8;
  --brand-primary: #818CF8;
}

* { box-sizing: border-box; margin: 0; padding: 0; }
body {
  background: #000;
  color: var(--brand-text);
  font-family: var(--brand-font-b);
  overflow: hidden;
  height: 100vh;
  width: 100vw;
  display: flex;
  align-items: center;
  justify-content: center;
  user-select: none;
}

#deck-container {
  position: relative;
  width: var(--slide-width);
  height: var(--slide-height);
  background: var(--brand-bg);
  box-shadow: 0 25px 50px -12px rgba(0, 0, 0, 0.7);
  overflow: hidden;
  border-radius: 8px;
  transform-origin: center center;
}

.slide {
  position: absolute;
  top: 0;
  left: 0;
  width: 100%%;
  height: 100%%;
  padding: 80px 120px;
  display: flex;
  flex-direction: column;
  justify-content: flex-start;
  background: var(--brand-bg);
  visibility: hidden;
  opacity: 0;
  pointer-events: none;
  transition: opacity 0.3s cubic-bezier(0.16, 1, 0.3, 1), transform 0.3s cubic-bezier(0.16, 1, 0.3, 1);
  transform: translateY(8px);
}

.slide.active {
  visibility: visible;
  opacity: 1;
  pointer-events: auto;
  transform: translateY(0);
}

/* Staggered micro-motion reveals */
.slide.active h1 { animation: slideReveal 0.4s ease forwards; }
.slide.active li:nth-child(1) { animation: slideReveal 0.4s 0.08s ease forwards; }
.slide.active li:nth-child(2) { animation: slideReveal 0.4s 0.16s ease forwards; }
.slide.active li:nth-child(3) { animation: slideReveal 0.4s 0.24s ease forwards; }
.slide.active li:nth-child(4) { animation: slideReveal 0.4s 0.32s ease forwards; }
.slide.active .split-card:nth-child(1) { animation: slideReveal 0.4s 0.1s ease forwards; }
.slide.active .split-card:nth-child(2) { animation: slideReveal 0.4s 0.2s ease forwards; }
.slide.active .metric-card { animation: slideReveal 0.4s 0.1s ease forwards; }
.slide.active .timeline-step { animation: slideReveal 0.4s 0.1s ease forwards; }

@keyframes slideReveal {
  from { opacity: 0; transform: translateY(12px); }
  to { opacity: 1; transform: translateY(0); }
}

@media (prefers-reduced-motion: reduce) {
  .slide, .slide * { animation: none !important; transition: none !important; }
}

/* Typography */
h1 {
  font-family: var(--brand-font-h);
  font-size: 3.4rem;
  font-weight: 700;
  color: var(--brand-primary);
  line-height: 1.15;
  margin-bottom: 32px;
  letter-spacing: -0.02em;
}

h2 {
  font-family: var(--brand-font-h);
  font-size: 2.0rem;
  font-weight: 500;
  color: var(--brand-muted);
  line-height: 1.3;
}

p, li {
  font-size: 1.6rem;
  line-height: 1.6;
  color: var(--brand-text);
}

li strong {
  color: var(--brand-primary);
  font-weight: 600;
}

ul {
  margin-left: 48px;
  margin-top: 24px;
  display: flex;
  flex-direction: column;
  gap: 20px;
}

/* Layout: Title */
.slide.layout-title {
  justify-content: center;
  align-items: center;
  text-align: center;
  padding: 100px 160px;
}
.slide.layout-title h1 {
  font-size: 4.8rem;
  margin-bottom: 24px;
}
.slide.layout-title .subtitle {
  font-size: 2.4rem;
  color: var(--brand-secondary);
  margin-bottom: 60px;
}
.slide.layout-title .meta {
  font-size: 1.4rem;
  color: var(--brand-muted);
}

/* Layout: Section */
.slide.layout-section {
  justify-content: center;
  align-items: center;
  text-align: center;
  background: linear-gradient(135deg, var(--brand-primary) 0%%, var(--brand-secondary) 100%%);
}
.slide.layout-section h1 {
  color: #FFF;
  font-size: 4.4rem;
}
.slide.layout-section h2 {
  color: rgba(255, 255, 255, 0.85);
  margin-top: 16px;
  font-size: 2.2rem;
}

/* Layout: Split */
.split-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 56px;
  margin-top: 32px;
  flex: 1;
}
.split-card {
  background: var(--brand-surface);
  border-radius: 12px;
  padding: 48px;
  border: 1px solid rgba(0, 0, 0, 0.08);
  box-shadow: 0 4px 6px -1px rgba(0, 0, 0, 0.04);
}
.split-card h3 {
  font-family: var(--brand-font-h);
  font-size: 1.8rem;
  color: var(--brand-primary);
  margin-bottom: 20px;
}

/* Layout: Metrics */
.metrics-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(320px, 1fr));
  gap: 36px;
  margin-top: 50px;
  flex: 1;
  align-items: center;
}
.metric-card {
  background: var(--brand-surface);
  border-radius: 16px;
  padding: 48px 32px;
  text-align: center;
  border: 1px solid rgba(0, 0, 0, 0.08);
  box-shadow: 0 10px 15px -3px rgba(0, 0, 0, 0.05);
}
.metric-val {
  font-family: var(--brand-font-h);
  font-size: 4.5rem;
  font-weight: 800;
  color: var(--brand-primary);
  line-height: 1;
  margin-bottom: 16px;
}
.metric-lbl {
  font-size: 1.4rem;
  color: var(--brand-muted);
  font-weight: 500;
}
.metric-delta {
  font-size: 1.2rem;
  font-weight: 600;
  margin-top: 14px;
  display: inline-block;
  padding: 6px 14px;
  border-radius: 20px;
}
.metric-delta.pos { color: #10B981; background: rgba(16, 185, 129, 0.12); }
.metric-delta.neg { color: #EF4444; background: rgba(239, 68, 68, 0.12); }

/* Layout: Quote */
.quote-box {
  margin-top: 60px;
  padding-left: 48px;
  border-left: 8px solid var(--brand-accent);
}
.quote-text {
  font-size: 2.8rem;
  font-style: italic;
  line-height: 1.35;
  color: var(--brand-primary);
  margin-bottom: 32px;
}
.quote-author {
  font-size: 1.8rem;
  font-weight: 600;
  color: var(--brand-muted);
}

/* Layout: Timeline */
.timeline-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(280px, 1fr));
  gap: 32px;
  margin-top: 60px;
  flex: 1;
  position: relative;
}
.timeline-step {
  background: var(--brand-surface);
  border-radius: 12px;
  padding: 40px 28px;
  text-align: center;
  border: 1px solid rgba(0, 0, 0, 0.08);
  position: relative;
}
.step-num-badge {
  width: 52px;
  height: 52px;
  background: var(--brand-primary);
  color: #FFF;
  border-radius: 50%%;
  display: flex;
  align-items: center;
  justify-content: center;
  font-weight: 700;
  font-size: 1.4rem;
  margin: -66px auto 20px auto;
  border: 4px solid var(--brand-bg);
}
.timeline-step h3 {
  font-size: 1.6rem;
  color: var(--brand-primary);
  margin-bottom: 12px;
}
.timeline-step p {
  font-size: 1.25rem;
  color: var(--brand-muted);
}

/* Controls & HUD */
#hud {
  position: absolute;
  bottom: 24px;
  right: 36px;
  font-size: 1.1rem;
  color: var(--brand-muted);
  opacity: 0.7;
  z-index: 100;
}
#progress {
  position: absolute;
  bottom: 0;
  left: 0;
  height: 6px;
  background: var(--brand-accent);
  transition: width 0.3s ease;
  z-index: 100;
}

#edit-badge {
  display: none;
  position: fixed;
  top: 16px;
  left: 16px;
  background: #F59E0B;
  color: #000;
  font-weight: 700;
  padding: 8px 16px;
  border-radius: 20px;
  box-shadow: 0 4px 6px rgba(0,0,0,0.3);
  z-index: 10000;
}
body.edit-mode #edit-badge { display: block; }
body.edit-mode [contenteditable="true"] { outline: 2px dashed #F59E0B; }

/* Presenter Mode Modal */
#presenter-modal {
  display: none;
  position: fixed;
  top: 0; left: 0; width: 100vw; height: 100vh;
  background: #111827;
  color: #F9FAFB;
  z-index: 9999;
  padding: 30px;
  grid-template-columns: 2fr 1fr;
  grid-template-rows: auto 1fr;
  gap: 24px;
}
#presenter-modal.active { display: grid; }
.pres-header { grid-column: 1 / -1; display: flex; justify-content: space-between; align-items: center; border-bottom: 1px solid #374151; padding-bottom: 12px; }
.pres-timer { font-size: 1.5rem; font-family: monospace; color: #10B981; }
.pres-notes { background: #1F2937; border-radius: 8px; padding: 24px; font-size: 1.25rem; line-height: 1.6; overflow-y: auto; color: #E5E7EB; }

/* Grid Overview Mode */
#grid-modal {
  display: none;
  position: fixed;
  top: 0; left: 0; width: 100vw; height: 100vh;
  background: rgba(15, 23, 42, 0.95);
  z-index: 9998;
  padding: 40px;
  overflow-y: auto;
}
#grid-modal.active {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(280px, 1fr));
  gap: 20px;
}
.grid-thumb {
  background: var(--brand-bg);
  border: 2px solid #334155;
  border-radius: 6px;
  aspect-ratio: 16 / 9;
  padding: 16px;
  cursor: pointer;
  overflow: hidden;
  transition: transform 0.2s, border-color 0.2s;
}
.grid-thumb:hover { transform: scale(1.03); border-color: var(--brand-accent); }
.grid-thumb h4 { font-size: 0.9rem; color: var(--brand-primary); margin-bottom: 6px; }

@media print {
  body { background: transparent; overflow: visible; }
  #deck-container { box-shadow: none; width: 100%%%%; height: auto; border-radius: 0; transform: none !important; }
  .slide { position: relative; display: flex !important; visibility: visible !important; opacity: 1 !important; page-break-after: always; height: 100vh; transform: none !important; }
  #hud, #progress, #presenter-modal, #grid-modal, #edit-badge { display: none !important; }
}
</style>
</head>
<body>

<div id="edit-badge">✏️ Edit Mode Active (Press E to exit)</div>

<div id="deck-container">
%s
  <div id="progress"></div>
  <div id="hud"><span id="hud-index">1</span> / <span id="hud-total">%d</span> | [P] Notes [O] Grid [E] Edit [T] Theme [F] Fullscreen</div>
</div>

<!-- Presenter Window -->
<div id="presenter-modal">
  <div class="pres-header">
    <h2>Presenter View — %s</h2>
    <div class="pres-timer" id="timer">00:00:00</div>
    <div>Slide <span id="pres-cur">1</span> / %d</div>
  </div>
  <div style="background:#000; border-radius:8px; display:flex; align-items:center; justify-content:center; overflow:hidden;" id="pres-preview">
    <!-- preview -->
  </div>
  <div class="pres-notes" id="pres-notes-text">
    <em>No speaker notes for this slide.</em>
  </div>
</div>

<!-- Grid Overview -->
<div id="grid-modal"></div>

<script>
(function() {
  const slides = Array.from(document.querySelectorAll('.slide'));
  const total = slides.length;
  const notes = %s;
  let current = 0;
  let startTime = Date.now();
  let timerInterval = null;

  function updateSlide(index) {
    if (index < 0) index = 0;
    if (index >= total) index = total - 1;
    current = index;

    slides.forEach((s, i) => {
      s.classList.toggle('active', i === current);
    });

    document.getElementById('hud-index').textContent = current + 1;
    document.getElementById('progress').style.width = ((current + 1) / total * 100) + '%%%%';

    // Update presenter view
    const presCur = document.getElementById('pres-cur');
    if (presCur) presCur.textContent = current + 1;
    const notesBox = document.getElementById('pres-notes-text');
    if (notesBox) {
      const txt = notes[current] || '<em>No speaker notes for this slide.</em>';
      notesBox.innerHTML = txt.replace(/\\n/g, '<br>');
    }
  }

  // Keyboard navigation
  window.addEventListener('keydown', (e) => {
    if (document.body.classList.contains('edit-mode') && e.key !== 'Escape' && e.key !== 'e' && e.key !== 'E') {
      return; // allow free text typing in edit mode
    }

    switch (e.key) {
      case 'ArrowRight':
      case 'ArrowDown':
      case ' ':
      case 'PageDown':
        e.preventDefault();
        updateSlide(current + 1);
        break;
      case 'ArrowLeft':
      case 'ArrowUp':
      case 'PageUp':
      case 'Backspace':
        e.preventDefault();
        updateSlide(current - 1);
        break;
      case 'Home':
        e.preventDefault();
        updateSlide(0);
        break;
      case 'End':
        e.preventDefault();
        updateSlide(total - 1);
        break;
      case 'f':
      case 'F':
        if (!document.fullscreenElement) {
          document.documentElement.requestFullscreen();
        } else {
          document.exitFullscreen();
        }
        break;
      case 'p':
      case 'P':
        togglePresenter();
        break;
      case 'o':
      case 'O':
      case 'Escape':
        toggleGrid();
        break;
      case 'e':
      case 'E':
        toggleEditMode();
        break;
      case 't':
      case 'T':
        document.body.classList.toggle('theme-alt');
        break;
    }
  });

  // Click to advance
  document.getElementById('deck-container').addEventListener('click', (e) => {
    if (document.body.classList.contains('edit-mode')) return;
    if (e.clientX > window.innerWidth / 2) {
      updateSlide(current + 1);
    } else {
      updateSlide(current - 1);
    }
  });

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
    if (g.classList.contains('active')) {
      g.innerHTML = '';
      slides.forEach((s, i) => {
        const thumb = document.createElement('div');
        thumb.className = 'grid-thumb';
        const h = s.querySelector('h1, h2');
        thumb.innerHTML = '<h4>Slide ' + (i + 1) + '</h4><p>' + (h ? h.textContent : '') + '</p>';
        thumb.addEventListener('click', () => {
          g.classList.remove('active');
          updateSlide(i);
        });
        g.appendChild(thumb);
      });
    }
  }

  // Uniform 1920x1080 stage matrix scale
  function resizeFit() {
    const el = document.getElementById('deck-container');
    const sx = (window.innerWidth - 40) / 1920;
    const sy = (window.innerHeight - 40) / 1080;
    const scale = Math.min(sx, sy, 1);
    el.style.transform = 'scale(' + scale + ')';
  }
  window.addEventListener('resize', resizeFit);
  resizeFit();
  updateSlide(0);
})();
</script>
</body>
</html>`,
		title,
		theme.PrimaryColor, theme.SecondaryColor, theme.AccentColor,
		theme.BackgroundColor, theme.SurfaceColor, theme.TextColor,
		theme.TextMutedColor,
		theme.FontHeading, theme.FontBody,
		slidesHTML.String(),
		len(deck.Slides),
		title, len(deck.Slides),
		notesJSON.String(),
	)

	return []byte(out), nil
}

func renderSingleSlideHTML(s Slide, deck *SlideDeck, isFirst bool) string {
	var b strings.Builder
	layoutClass := "layout-" + string(s.Layout)
	activeClass := ""
	if isFirst {
		activeClass = " active"
	}

	fmt.Fprintf(&b, `  <div class="slide %s%s" data-index="%d">`+"\n", layoutClass, activeClass, s.Index)

	switch s.Layout {
	case LayoutTitle:
		fmt.Fprintf(&b, `    <h1>%s</h1>`+"\n", html.EscapeString(s.Title))
		sub := cmp.Or(s.Subhead, deck.Subtitle)
		if sub != "" {
			fmt.Fprintf(&b, `    <div class="subtitle">%s</div>`+"\n", html.EscapeString(sub))
		}
		var meta []string
		if deck.Author != "" {
			meta = append(meta, html.EscapeString(deck.Author))
		}
		if deck.Date != "" {
			meta = append(meta, html.EscapeString(deck.Date))
		}
		if len(meta) > 0 {
			fmt.Fprintf(&b, `    <div class="meta">%s</div>`+"\n", strings.Join(meta, " • "))
		}

	case LayoutSection:
		fmt.Fprintf(&b, `    <h1>%s</h1>`+"\n", html.EscapeString(s.Title))
		if s.Subhead != "" {
			fmt.Fprintf(&b, `    <h2>%s</h2>`+"\n", html.EscapeString(s.Subhead))
		}

	case LayoutSplit:
		fmt.Fprintf(&b, `    <h1>%s</h1>`+"\n", html.EscapeString(s.Title))
		b.WriteString(`    <div class="split-grid">` + "\n")
		for _, col := range s.Columns {
			b.WriteString(`      <div class="split-card">` + "\n")
			if col.Header != "" {
				fmt.Fprintf(&b, `        <h3>%s</h3>`+"\n", html.EscapeString(col.Header))
			}
			if len(col.Items) > 0 {
				b.WriteString("        <ul>\n")
				for _, it := range col.Items {
					lead, rest := parseLeadIn(it)
					if lead != "" {
						fmt.Fprintf(&b, `          <li><strong>%s:</strong> %s</li>`+"\n", html.EscapeString(lead), html.EscapeString(rest))
					} else {
						fmt.Fprintf(&b, `          <li>%s</li>`+"\n", html.EscapeString(it))
					}
				}
				b.WriteString("        </ul>\n")
			}
			b.WriteString("      </div>\n")
		}
		b.WriteString("    </div>\n")

	case LayoutMetrics:
		fmt.Fprintf(&b, `    <h1>%s</h1>`+"\n", html.EscapeString(s.Title))
		b.WriteString(`    <div class="metrics-grid">` + "\n")
		for _, m := range s.Metrics {
			b.WriteString(`      <div class="metric-card">` + "\n")
			fmt.Fprintf(&b, `        <div class="metric-val">%s</div>`+"\n", html.EscapeString(m.Value))
			fmt.Fprintf(&b, `        <div class="metric-lbl">%s</div>`+"\n", html.EscapeString(m.Label))
			if m.Delta != "" {
				deltaClass := "pos"
				if m.Positive != nil && !*m.Positive {
					deltaClass = "neg"
				}
				fmt.Fprintf(&b, `        <div class="metric-delta %s">%s</div>`+"\n", deltaClass, html.EscapeString(m.Delta))
			}
			b.WriteString("      </div>\n")
		}
		b.WriteString("    </div>\n")

	case LayoutQuote:
		if s.Title != "" {
			fmt.Fprintf(&b, `    <h2>%s</h2>`+"\n", html.EscapeString(s.Title))
		}
		b.WriteString(`    <div class="quote-box">` + "\n")
		fmt.Fprintf(&b, `      <div class="quote-text">“%s”</div>`+"\n", html.EscapeString(s.QuoteText))
		if s.QuoteAuthor != "" {
			fmt.Fprintf(&b, `      <div class="quote-author">— %s</div>`+"\n", html.EscapeString(s.QuoteAuthor))
		}
		b.WriteString("    </div>\n")

	case LayoutTimeline:
		fmt.Fprintf(&b, `    <h1>%s</h1>`+"\n", html.EscapeString(s.Title))
		b.WriteString(`    <div class="timeline-grid">` + "\n")
		for _, st := range s.Steps {
			b.WriteString(`      <div class="timeline-step">` + "\n")
			fmt.Fprintf(&b, `        <div class="step-num-badge">%d</div>`+"\n", st.Number)
			fmt.Fprintf(&b, `        <h3>%s</h3>`+"\n", html.EscapeString(st.Title))
			if st.Detail != "" {
				fmt.Fprintf(&b, `        <p>%s</p>`+"\n", html.EscapeString(st.Detail))
			}
			b.WriteString("      </div>\n")
		}
		b.WriteString("    </div>\n")

	default:
		// LayoutContent / Default
		fmt.Fprintf(&b, `    <h1>%s</h1>`+"\n", html.EscapeString(s.Title))
		if len(s.Bullets) > 0 {
			b.WriteString("    <ul>\n")
			for _, it := range s.Bullets {
				lead, rest := parseLeadIn(it)
				if lead != "" {
					fmt.Fprintf(&b, `      <li><strong>%s:</strong> %s</li>`+"\n", html.EscapeString(lead), html.EscapeString(rest))
				} else {
					fmt.Fprintf(&b, `      <li>%s</li>`+"\n", html.EscapeString(it))
				}
			}
			b.WriteString("    </ul>\n")
		}
	}

	b.WriteString("  </div>\n")
	return b.String()
}
