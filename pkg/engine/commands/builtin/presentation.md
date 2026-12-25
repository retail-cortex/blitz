---
description: "Interview the user and generate an executive PowerPoint (.pptx) or interactive HTML slide presentation"
argument-hint: "[presentation topic, target audience, or source notes]"
skill: presentation
agent: scribe
tier: lightweight
allowed-tools: [read_file, create_file, replace_in_file, list_files, glob, grep, inspect_table, export_pptx, export_html_slides, open_page, open_file, ask_user_question, todo]
---
Create a presentation, following your phases: interview me about the objective, audience, format, and structure, detect any workspace branding, author the slide deck in Markdown across title/split/metrics/quote layouts, and render both PowerPoint (.pptx) and standalone HTML slides. $ARGUMENTS
