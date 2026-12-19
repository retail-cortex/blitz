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

// Declarative ```chart / ```vega-lite renderer in Markdown previews and chat
// (VIZ-01..VIZ-03). Mirrors MermaidBlock in mermaid.tsx.

import { useContext, useEffect, useRef, useState } from "react";
import { mdiChartBar, mdiCheck, mdiCodeTags, mdiContentCopy, mdiDownload } from "@mdi/js";
import { IconButton } from "@blitz/webui";
import { CodeBlock } from "../CodeBlock";
import { t } from "../i18n";
import { useFileLinks } from "../files/links";
import { DocContext } from "../Markdown";
import { diagramControls, panZoom } from "../panzoom";
import { useApp } from "../state";
import { drawChartAsPicture, renderChartSVG, resolveChartRows } from "./chartEngine";

/** Renders a ```chart or ```vega-lite JSON code block using Vega-Lite. */
export function ChartBlock({ source, lang = "chart" }: { source: string; lang?: string }) {
  const { theme } = useApp();
  const doc = useContext(DocContext);
  const links = useFileLinks();
  const dir = doc?.dir ?? links?.dir ?? "";
  const docPath = doc?.path ?? null;
  const externalRoots = doc?.externalRoots ?? links?.externalRoots;
  const [svg, setSvg] = useState("");
  const [error, setError] = useState("");
  const [showSource, setShowSource] = useState(false);
  const [copied, setCopied] = useState(false);
  const host = useRef<HTMLDivElement>(null);
  const controls = useRef<HTMLSpanElement>(null);
  const svgRef = useRef(svg);
  const rowsRef = useRef<Record<string, unknown>[] | undefined>(undefined);
  svgRef.current = svg;

  useEffect(() => {
    let live = true;
    const timer = setTimeout(async () => {
      try {
        const rows = await resolveChartRows(source, dir, docPath, externalRoots);
        rowsRef.current = rows;
        const rendered = await renderChartSVG(source, theme, rows);
        if (live) {
          setSvg(rendered);
          setError("");
        }
      } catch (e: unknown) {
        if (live) {
          setSvg("");
          setError(e instanceof Error ? e.message : String(e));
        }
      }
    }, 200);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [source, theme, dir, docPath, externalRoots]);

  useEffect(() => {
    if (host.current) host.current.innerHTML = svg;
  }, [svg, showSource]);

  const drawn = !!svg && !showSource;
  useEffect(() => {
    if (!drawn || !host.current || !controls.current) return;
    const pz = panZoom(host.current);
    const box = diagramControls(pz, () => svgRef.current);
    controls.current.replaceChildren(box);
    return () => {
      pz.destroy();
      box.remove();
    };
  }, [drawn]);

  const downloadPNG = async () => {
    try {
      const rows = rowsRef.current ?? (await resolveChartRows(source, dir, docPath, externalRoots));
      const pic = await drawChartAsPicture(source, rows);
      const blob = new Blob([new Uint8Array(pic.png)], { type: "image/png" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = "chart.png";
      a.click();
      URL.revokeObjectURL(url);
    } catch {
      // ignore download cancellation
    }
  };

  if (!svg) {
    return (
      <>
        <CodeBlock lang={lang}>{source}</CodeBlock>
        {error && <p className="mermaid-error t-body-small muted">{t("desktop.chart.error", { error: error.split("\n")[0] })}</p>}
      </>
    );
  }

  return (
    <div className="code-block mermaid-block chart-block" data-source={source}>
      <div className="code-head">
        <span className="t-label muted">{lang}</span>
        <span className="code-head-actions">
          <span ref={controls} />
          <IconButton icon={mdiDownload} label={t("desktop.chart.download_png")} small onClick={() => void downloadPNG()} />
          <IconButton
            icon={showSource ? mdiChartBar : mdiCodeTags}
            label={showSource ? t("desktop.chart.show") : t("desktop.chart.source")}
            small
            onClick={() => setShowSource((s) => !s)}
          />
          <IconButton
            icon={copied ? mdiCheck : mdiContentCopy}
            label={copied ? t("desktop.code.copied") : t("desktop.code.copy")}
            small
            onClick={() =>
              navigator.clipboard?.writeText(source).then(() => {
                setCopied(true);
                setTimeout(() => setCopied(false), 1500);
              })
            }
          />
        </span>
      </div>
      {showSource ? (
        <pre>
          <code>{source}</code>
        </pre>
      ) : (
        <div className="mermaid-diagram chart-canvas" ref={host} role="img" aria-label={t("desktop.chart.label")} />
      )}
    </div>
  );
}
