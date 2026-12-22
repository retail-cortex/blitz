/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { useEffect, useState } from "react";
import { mdiScaleBalance } from "@mdi/js";
import { licenseText, type LicenseText } from "./desktop";
import { message } from "./errors";
import { t } from "./i18n";
import { Segmented } from "@blitz/webui";
import { Drawer } from "@blitz/webui";

/**
 * Blitz's license terms (spec_030_release_readiness RR-05): the NOTICE,
 * the Apache License and the third-party notices, as the app embeds them.
 * Opened from Settings › System › About and by /license.
 */
export function LicenseDrawer({ initial, onClose }: { initial: LicenseText; onClose: () => void }) {
  const [which, setWhich] = useState<LicenseText>(initial);
  const [text, setText] = useState("");
  const [error, setError] = useState("");
  useEffect(() => {
    let live = true;
    setText("");
    setError("");
    licenseText(which).then(
      (s) => live && setText(s),
      (e) => live && setError(message(e)),
    );
    return () => {
      live = false;
    };
  }, [which]);
  return (
    <Drawer title={t("desktop.license.title")} icon={mdiScaleBalance} onClose={onClose} className="license-drawer">
      <div className="stack" style={{ gap: 12 }}>
        <Segmented<LicenseText>
          label={t("desktop.license.title")}
          value={which}
          onChange={setWhich}
          options={[
            { value: "notice", label: t("desktop.license.notice") },
            { value: "full", label: t("desktop.license.full") },
            { value: "third-party", label: t("desktop.license.third_party") },
          ]}
        />
        {error ? <p className="error-text">{error}</p> : <pre className="license-text">{text || t("desktop.checking")}</pre>}
      </div>
    </Drawer>
  );
}
