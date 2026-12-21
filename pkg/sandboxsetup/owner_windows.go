// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package sandboxsetup

import "os"

// owner is the user ID that owns the file info describes: none on
// Windows, where Fix doesn't run.
func owner(os.FileInfo) (uint32, bool) { return 0, false }
