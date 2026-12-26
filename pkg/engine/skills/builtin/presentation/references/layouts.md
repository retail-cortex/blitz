# Slide Layout Syntax Reference

The presentation engine recognizes the following layout structures:

---

## 1. Title Slide (`<!-- layout: title -->`)

```markdown
# Q4 Platform Architecture Review
## Scaling Towards 100M Daily Requests

<!-- note: Welcome executive leadership. Remind everyone of our core Q4 goals. -->
```

---

## 2. Section Divider (`<!-- layout: section -->`)

```markdown
<!-- layout: section -->

# Part II: Engine Performance
## Sub-5ms Orchestration
```

---

## 3. Two-Column Split Layout (`<!-- layout: split -->`)

Columns are separated by `|||` or `<!-- column -->`:

```markdown
<!-- layout: split -->

# Engine Architecture Comparison

## Monolithic Gateway
- High memory footprint
- Tight deployment coupling
- Blast radius risks across services

|||

## Distributed Hub-and-Spoke
- Independent specialized agents
- Tiered cost routing (up to 80% savings)
- Isolated sandbox worktrees

<!-- note: Emphasize the security isolation between untrusted plugins and core engine. -->
```

---

## 4. Key Metrics & KPI Cards (`<!-- layout: metrics -->`)

Each `### <Value>` header followed by label and delta is rendered as a standalone callout card:

```markdown
<!-- layout: metrics -->

# Operational Impact & Efficiency

### $2.4M
- Annual Compute Savings
- +48% YoY

### 99.995%
- Service Availability
- +0.02%

### 18ms
- P99 Response Latency
- -14ms
```

---

## 5. Quote Callout (`<!-- layout: quote -->`)

```markdown
<!-- layout: quote -->

# Customer Validation

> "Migrating to Blitz reduced our test-suite execution time from 14 minutes to 45 seconds while cutting token costs by more than half."
— Principal Architect, Global FinTech
```

---

## 6. Standard Content & Bullets (`<!-- layout: content -->`)

```markdown
# Strategic Roadmap: 2027

- **Q1**: Multi-cloud autonomous gateway federation
- **Q2**: Native binary compilation for local fine-tuned models
- **Q3**: Enterprise policy compliance with automated audit logging
- **Q4**: Real-time collaborative canvas editing across desktop and web
```
