---
name: presentation
description: "Author executive-ready slide presentations in 16:9 widescreen PowerPoint (.pptx) and standalone interactive HTML format: interview the user about audience, goals, and style, detect workspace branding guidelines, structure slides across title/split/metrics/quote layouts, and render deliverables"
tags: [presentation, slides, powerpoint, pptx, html-slides, documentation, branding]
version: "1.0.0"
author: "Blitz"
category: documentation
agents: [conductor, scribe]
trigger_phrases:
  - make a presentation
  - create slides
  - powerpoint presentation
  - generate slide deck
  - html slides
---
# Presentation & Slide Deck Authoring

Create modern, high-impact presentation decks in **PowerPoint (`.pptx`)** and **responsive standalone HTML** format.

Follow these phases in order, keeping the user informed of progress with `todo`.

## Phase 1: Clarifying Interview

Before generating slides, interview the user using `ask_user_question` (2–3 questions with clear choices) to establish:

1. **Objective & Audience:**
   - Executive / Board: concise, strategic, metric-driven, high contrast.
   - Engineering / Architecture: technical diagrams, code blocks, trade-off comparisons.
   - Product / Customer: problem/solution narrative, feature showcases, customer quotes.
   - Keynote / All-Hands: bold visual statements, high-impact single-concept slides.
2. **Length & Structure:**
   - Quick Summary: 5–7 slides.
   - Standard Briefing: 8–12 slides.
   - Comprehensive Deck: 15–20 slides.
3. **Format & Visual Tone:**
   - Formats: PowerPoint (`.pptx`), interactive HTML slides, or both.
   - Theme: Workspace brand (if detected), Modern Dark Mode, or Classic Corporate.

If the user gave all requirements in their prompt (or in an unattended run), skip the interview and proceed directly with reasonable defaults.

## Phase 2: Detect Workspace Branding

Check whether the workspace declares branding design tokens:
- Inspect `brand.json`, `theme.json`, `references/brand.md`, `.agents/brand.md`, or skills declaring brand references.
- `export_pptx` and `export_html_slides` automatically inspect the workspace directory via `DetectBrand`, extracting primary/secondary colors, typography, and logos with WCAG-compliant contrast adjustment.

## Phase 3: Slide Architecture & Layouts

A compelling presentation moves through a deliberate narrative arc:
1. **Title Slide (`layout: title`)**: Headline, subtitle, presenter attribution, date.
2. **Context & Stakes (`layout: content` or `layout: split`)**: What problem we are solving and why it matters now.
3. **Core Pillars / Architecture (`layout: split` or `layout: content`)**: The 2–3 foundational concepts or solutions.
4. **Evidence & Key Results (`layout: metrics`)**: Hard numbers, KPI cards, and percentage deltas.
5. **Validation / Voice of Customer (`layout: quote`)**: Customer testimonial, partner quote, or strategic alignment.
6. **Roadmap & Next Steps (`layout: content`)**: Clear milestones, ownership, and calls to action.

Consult `references/layouts.md` via `read_skill_file` for complete Markdown syntax examples.

## Phase 4: Write Slide Markdown

Draft the slide deck in Markdown (e.g. in `.agents/scratch/slides.md` or a requested path) using:
- `---` to separate slides.
- Layout directives: `<!-- layout: title | section | split | metrics | quote | content -->`.
- Column separator `|||` for two-column split layouts.
- Metric cards: `### $14M` followed by label and delta `- +45% YoY`.
- Speaker notes: `<!-- note: ... -->` or `Note: ...` on each slide to empower the presenter.
- Images (PNG, JPEG, GIF): when `generate_image` is available and visuals elevate the deck (hero cover, architecture visual, conceptual illustration), generate workspace-local images (e.g. `.agents/scratch/slides-img/hero.png`, `aspect_ratio: "16:9"` or `"4:3"`) and embed them with `![alt](path)` inside `title`, `split` columns, or `content` slides. `export_pptx` packages them into `ppt/media/` via `<p:pic>`, and `export_html_slides` inlines them as offline base64 data URIs. External URLs and paths escaping the workspace are ignored.

## Phase 5: Render Deliverables & Preview

1. Call `export_pptx` to generate the `.pptx` presentation.
2. Call `export_html_slides` to generate the standalone `.html` presentation.
3. For HTML slides, call `open_page` so the user can preview the presentation in Blitz's embedded browser or their system browser.
4. Finish with a terse summary of what was generated, slide count, and output paths.
