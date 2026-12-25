# Branding & Visual Identity Reference

The slide generator automatically searches the workspace for brand assets and design tokens.

---

## 1. Supported Branding Formats

### JSON (`brand.json` or `theme.json`)
```json
{
  "name": "Acme Enterprise",
  "primary_color": "#0F2027",
  "secondary_color": "#203A43",
  "accent_color": "#2C5364",
  "background_color": "#FFFFFF",
  "text_color": "#1A202C",
  "font_heading": "Inter",
  "font_body": "Inter",
  "dark_mode": false
}
```

### Markdown (`references/brand.md` or `.agents/brand.md`)
```markdown
# Brand Guidelines

Primary brand color: #1B365D
Secondary color: #4A90E2
Accent highlight: #F5A623
Typography: font-family: "Helvetica Neue", Arial, sans-serif
```

---

## 2. Color Roles & Accessibility
- **Primary Color**: Used for major titles, key metrics, and section backgrounds.
- **Secondary Color**: Used for subtitles, card headers, and visual emphasis.
- **Accent Color**: Used for quote bars, progress indicators, and badges.
- **Background & Text**: The generator automatically checks WCAG contrast ratios. If custom background and text colors do not provide at least 4.0:1 contrast, the engine automatically selects an accessible high-contrast text color (`#0F172A` on light, `#F8FAFC` on dark).
