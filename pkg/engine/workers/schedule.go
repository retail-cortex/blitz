// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package workers

import "github.com/retail-cortex/blitz/pkg/jobspec"

// Schedule is when a worker runs.
type Schedule = jobspec.Schedule

// ParseSchedule understands a schedule, as jobspec.ParseSchedule.
func ParseSchedule(text, tz string) (Schedule, error) { return jobspec.ParseSchedule(text, tz) }
