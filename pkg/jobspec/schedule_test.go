// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package jobspec

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseScheduleValid(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		tz       string
		wantCron string
		wantLoc  string
	}{
		{name: "five-field cron", text: "0 6 * * *", tz: "UTC", wantCron: "0 6 * * *", wantLoc: "UTC"},
		{name: "descriptor", text: "@every 90m", tz: "", wantCron: "@every 90m", wantLoc: time.Local.String()},
		{name: "simple hourly", text: "Hourly.", tz: "UTC", wantCron: "@hourly", wantLoc: "UTC"},
		{name: "simple daily", text: "Every day", tz: "UTC", wantCron: "@daily", wantLoc: "UTC"},
		{name: "simple weekly", text: "weekly", tz: "UTC", wantCron: "@weekly", wantLoc: "UTC"},
		{name: "simple monthly", text: "every month", tz: "UTC", wantCron: "@monthly", wantLoc: "UTC"},
		{name: "every minute implicit one", text: "every minute", tz: "UTC", wantCron: "*/1 * * * *", wantLoc: "UTC"},
		{name: "every 15 minutes", text: "every fifteen minutes", tz: "UTC", wantCron: "*/15 * * * *", wantLoc: "UTC"},
		{name: "every 7 minutes non-divisor", text: "every 7 minutes", tz: "UTC", wantCron: "@every 7m", wantLoc: "UTC"},
		{name: "every 90 minutes over hour", text: "every 90 minutes", tz: "UTC", wantCron: "@every 90m", wantLoc: "UTC"},
		{name: "every two hours", text: "Every two hours", tz: "UTC", wantCron: "0 */2 * * *", wantLoc: "UTC"},
		{name: "every 5 hours non-divisor", text: "every 5 hours", tz: "UTC", wantCron: "@every 5h", wantLoc: "UTC"},
		{name: "every 30 hours over day", text: "every 30 hours", tz: "UTC", wantCron: "@every 30h", wantLoc: "UTC"},
		{name: "every one day", text: "every one day", tz: "UTC", wantCron: "@daily", wantLoc: "UTC"},
		{name: "every 3 days", text: "every 3 days", tz: "UTC", wantCron: "@every 72h", wantLoc: "UTC"},
		{name: "daily at 6 AM", text: "Daily at 6 AM", tz: "UTC", wantCron: "0 6 * * *", wantLoc: "UTC"},
		{name: "every day at noon", text: "every day at noon", tz: "UTC", wantCron: "0 12 * * *", wantLoc: "UTC"},
		{name: "each day at midnight", text: "each day at midnight", tz: "UTC", wantCron: "0 0 * * *", wantLoc: "UTC"},
		{name: "weekdays 24h clock", text: "weekdays at 18:30", tz: "UTC", wantCron: "30 18 * * 1-5", wantLoc: "UTC"},
		{name: "weekends at 12 AM", text: "weekends at 12 AM", tz: "UTC", wantCron: "0 0 * * 0,6", wantLoc: "UTC"},
		{name: "every weekend at 12 PM", text: "every weekend at 12 PM", tz: "UTC", wantCron: "0 12 * * 0,6", wantLoc: "UTC"},
		{name: "every Monday at 8 PM", text: "Every Monday at 8 PM", tz: "America/New_York", wantCron: "0 20 * * 1", wantLoc: "America/New_York"},
		{name: "on tues dotted meridiem", text: "on tues at 8:15 a.m.", tz: "UTC", wantCron: "15 8 * * 2", wantLoc: "UTC"},
		{name: "plural weekday dotted pm", text: "Fridays at 3:45 p.m.", tz: "UTC", wantCron: "45 15 * * 5", wantLoc: "UTC"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSchedule(tc.text, tc.tz)
			require.NoError(t, err)
			assert.Equal(t, tc.wantCron, got.Cron)
			assert.Equal(t, tc.wantLoc, got.Location.String())
		})
	}
}

func TestParseScheduleErrors(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		tz      string
		wantErr string
	}{
		{name: "unknown time zone", text: "@daily", tz: "Mars/Olympus", wantErr: `unknown time zone "Mars/Olympus"`},
		{name: "empty schedule", text: "   ", tz: "UTC", wantErr: "no schedule"},
		{name: "invalid descriptor", text: "@bogus", tz: "UTC", wantErr: `schedule "@bogus"`},
		{name: "invalid cron minute", text: "99 * * * *", tz: "UTC", wantErr: `schedule "99 * * * *"`},
		{name: "unknown plain phrase", text: "whenever", tz: "UTC", wantErr: `isn't understood`},
		{name: "every zero minutes", text: "every 0 minutes", tz: "UTC", wantErr: `isn't understood`},
		{name: "every unknown number", text: "every few hours", tz: "UTC", wantErr: `isn't understood`},
		{name: "unknown weekday", text: "every funday at 8 AM", tz: "UTC", wantErr: `isn't understood`},
		{name: "non-time clock", text: "daily at tea time", tz: "UTC", wantErr: `isn't a time of day`},
		{name: "zero hour with am", text: "daily at 0 AM", tz: "UTC", wantErr: `isn't a time of day`},
		{name: "thirteen hour with pm", text: "daily at 13 PM", tz: "UTC", wantErr: `isn't a time of day`},
		{name: "hour out of 24h range", text: "daily at 25:00", tz: "UTC", wantErr: `isn't a time of day`},
		{name: "minute out of range", text: "daily at 12:60", tz: "UTC", wantErr: `isn't a time of day`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseSchedule(tc.text, tc.tz)
			require.Error(t, err)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestScheduleNext(t *testing.T) {
	sched, err := ParseSchedule("daily at 6 AM", "America/New_York")
	require.NoError(t, err)

	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)

	base := time.Date(2026, 6, 10, 9, 0, 0, 0, time.UTC) // 05:00 EDT
	next := sched.Next(base)
	assert.Equal(t, time.Date(2026, 6, 10, 6, 0, 0, 0, loc), next)
}

func TestLooksLikeCron(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{name: "descriptor", in: "@daily", want: true},
		{name: "five numeric fields", in: "0 6 * * 1-5", want: true},
		{name: "too few fields", in: "0 6 * *", want: false},
		{name: "five words without digits", in: "every single day at noon", want: false},
		{name: "disallowed punctuation", in: "0 6 * * !", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, looksLikeCron(tc.in))
		})
	}
}
