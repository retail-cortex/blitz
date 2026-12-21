/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { useEffect, useState } from "react";
import { workers } from "./api";
import { message } from "./errors";

/**
 * The home workspace (~/.blitz/home, spec_023_workers WK-60), where the
 * global jobs and the global evals run: its folder once the service has
 * said (made when missing), or why it couldn't.
 */
export function useHomeWorkspace(): { dir: string; error: string } {
  const [home, setHome] = useState({ dir: "", error: "" });
  useEffect(() => {
    let live = true;
    workers.listAllWorkers({}).then(
      (r) => live && setHome({ dir: r.home, error: "" }),
      (e) => live && setHome({ dir: "", error: message(e) }),
    );
    return () => {
      live = false;
    };
  }, []);
  return home;
}
