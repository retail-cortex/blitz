/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { useState, type ReactNode } from "react";
import { mdiInformationOutline, mdiScaleBalance, mdiShieldLockOutline } from "@mdi/js";
import { t } from "../i18n";
import { Button, Icon, IconButton } from "@blitz/webui";

/** The questions the comparison answers, in order. */
const aspects = ["for", "when", "sees", "fails", "example"] as const;

/**
 * What tells rules from guardrails, at the top of both Studio pages
 * (spec_041_gates GT-11): rules check the work against the team's
 * expectations at the turn's edges and can send it back; guardrails keep
 * every step safe and within limits, built in or your own, and never ask
 * for a revision. The page shown (current) is marked, and the other is a
 * button away (onOther).
 */
export function RulesOrGuardrails({ current, onOther }: { current: "rules" | "guardrails"; onOther?: () => void }) {
  const other = current === "rules" ? "guardrails" : "rules";
  return (
    <section className="card outlined rules-or-guardrails" aria-label={t("desktop.gates.compare")}>
      <div className="rog-grid" role="table" aria-label={t("desktop.gates.compare")}>
        <div role="row" className="rog-row rog-head">
          <span role="columnheader" />
          {(["rules", "guardrails"] as const).map((k) => (
            <span key={k} role="columnheader" className={`rog-kind ${k === current ? "on" : ""}`}>
              <Icon path={k === "rules" ? mdiScaleBalance : mdiShieldLockOutline} size="sm" />
              {t(`desktop.gates.${k}`)}
              {k === current && <small className="muted"> · {t("desktop.gates.here")}</small>}
            </span>
          ))}
        </div>
        {aspects.map((a) => (
          <div key={a} role="row" className="rog-row">
            <span role="rowheader" className="t-label muted">
              {t(`desktop.gates.aspect.${a}`)}
            </span>
            {(["rules", "guardrails"] as const).map((k) => (
              <span key={k} role="cell" className={`t-body-sm ${k === current ? "on" : "muted"}`}>
                {t(`desktop.gates.${k}.${a}`)}
              </span>
            ))}
          </div>
        ))}
      </div>
      {onOther && (
        <div className="row" style={{ gap: 8 }}>
          <span className="t-body-sm muted spacer">{t(`desktop.gates.use_${other}`)}</span>
          <Button small icon={other === "rules" ? mdiScaleBalance : mdiShieldLockOutline} onClick={onOther}>
            {t(`desktop.gates.open_${other}`)}
          </Button>
        </div>
      )}
    </section>
  );
}

/**
 * A Rules or Guardrails page's title row: its title, an (i) beside it
 * that shows or hides the comparison (hidden at first: vertical space is
 * dear), then the page's own buttons (actions); a line under it
 * (subtitle: where its files are), then the comparison when open.
 */
export function GatesTitle({ current, title, subtitle, actions, onOther }: { current: "rules" | "guardrails"; title: string; subtitle?: ReactNode; actions?: ReactNode; onOther?: () => void }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <div className="row side-head">
        <span className="t-title-sm">{title}</span>
        <IconButton icon={mdiInformationOutline} label={t("desktop.gates.compare")} small selected={open} aria-expanded={open} onClick={() => setOpen((o) => !o)} />
        <span className="spacer" />
        {actions}
      </div>
      {subtitle}
      {open && <RulesOrGuardrails current={current} onOther={onOther} />}
    </>
  );
}
