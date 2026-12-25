// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package gitcred

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRun(t *testing.T) {
	answer := func(_ context.Context, protocol, host string) (string, string, bool, error) {
		switch host {
		case "blitz.acme.com", "127.0.0.1:8080", "localhost", "[::1]:9000":
			return "blitz", "at-1", true, nil
		case "down.acme.com":
			return "", "", false, errors.New("sign in to Blitz")
		}
		return "", "", false, nil
	}
	noErr := func(t *testing.T, err error) {
		t.Helper()
		assert.NoError(t, err)
	}
	errContains := func(sub string) func(*testing.T, error) {
		return func(t *testing.T, err error) {
			t.Helper()
			assert.ErrorContains(t, err, sub)
		}
	}
	cases := map[string]struct {
		action, in, out string
		checkErr        func(*testing.T, error)
	}{
		"the service's host": {"get", "protocol=https\nhost=blitz.acme.com\npath=git/plans.git\n\n", "username=blitz\npassword=at-1\n", noErr},
		"another host":       {"get", "protocol=https\nhost=github.com\n", "", noErr},
		"not over http":      {"get", "protocol=ssh\nhost=blitz.acme.com\n", "", noErr},
		// N26 safety-enterprise#23: http only to this computer.
		"http elsewhere":    {"get", "protocol=http\nhost=blitz.acme.com\n", "", noErr},
		"http to 127.0.0.1": {"get", "protocol=http\nhost=127.0.0.1:8080\n", "username=blitz\npassword=at-1\n", noErr},
		"http to localhost": {"get", "protocol=http\nhost=localhost\n", "username=blitz\npassword=at-1\n", noErr},
		"http to ::1":       {"get", "protocol=http\nhost=[::1]:9000\n", "username=blitz\npassword=at-1\n", noErr},
		"signed out":        {"get", "protocol=https\nhost=down.acme.com\n", "", errContains("sign in to Blitz")},
		"store keeps none":  {"store", "protocol=https\nhost=blitz.acme.com\npassword=x\n", "", noErr},
		"erase":             {"erase", "protocol=https\n", "", noErr},
		"something else":    {"list", "", "", errContains("isn't get, store or erase")},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			err := Run(context.Background(), c.action, strings.NewReader(c.in), &out, answer)
			c.checkErr(t, err)
			assert.Equal(t, c.out, out.String())
		})
	}
	assert.Equal(t, Request{"a": "1", "b": "x=y"}, Read(strings.NewReader("a=1\nb=x=y\nnope\n\nc=3\n")))
}
