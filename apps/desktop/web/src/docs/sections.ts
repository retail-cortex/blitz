/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// The guide's sections, each a link of its own in the Help menu
// (DSK-103), in the site's order. docs.test.ts checks each is a page the
// app carries.
import { mdiApps, mdiCompassOutline, mdiRocketLaunchOutline, mdiSchoolOutline, mdiTagOutline } from "@mdi/js";

/** A section of the guide: its page, its label's catalog key, its icon. */
export interface DocSection {
  page: string;
  labelKey: string;
  icon: string;
}

/** The sections, in the site's order. */
export const docSections: DocSection[] = [
  { page: "getting-started", labelKey: "desktop.menu.docs.getting_started", icon: mdiRocketLaunchOutline },
  { page: "tutorials", labelKey: "desktop.menu.docs.tutorials", icon: mdiSchoolOutline },
  { page: "products", labelKey: "desktop.menu.docs.products", icon: mdiApps },
  { page: "guide", labelKey: "desktop.menu.docs.guide", icon: mdiCompassOutline },
  { page: "releases", labelKey: "desktop.menu.docs.releases", icon: mdiTagOutline },
];
