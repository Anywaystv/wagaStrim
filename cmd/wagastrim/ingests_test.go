// SPDX-FileCopyrightText: 2026 wagaStrim contributors
// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/Anywaystv/wagaStrim/internal/config"
	"github.com/stretchr/testify/require"
)

const statsCommand = "stats"

func TestControlCommands(t *testing.T) {
	const removeAction = "remove"
	cfg := &config.Config{ControlPort: 7333, ControlToken: "test-admin"}
	for _, tc := range []struct {
		args         []string
		method, path string
	}{
		{[]string{"list"}, "GET", "ingests"},
		{[]string{statsCommand}, "GET", statsCommand},
		{[]string{"add", `Cam "A"`}, "POST", "ingests"},
		{[]string{"reset-key", "abc"}, "POST", "ingests/abc/reset-key"},
		{[]string{removeAction, "abc"}, "DELETE", "ingests/abc"},
	} {
		t.Run(tc.args[0], func(t *testing.T) {
			req, err := controlRequest(t.Context(), cfg, tc.args)
			require.NoError(t, err)
			require.Equal(t, tc.method, req.Method)
			require.Equal(t, "http://127.0.0.1:7333/control/"+tc.path, req.URL.String())
			require.Equal(t, "Bearer test-admin", req.Header.Get("Authorization"))
			if tc.args[0] == "add" {
				body, readErr := io.ReadAll(req.Body)
				require.NoError(t, readErr)
				require.JSONEq(t, `{"label":"Cam \"A\""}`, string(body))
			}
		})
	}
	for _, args := range [][]string{{removeAction}, {removeAction, ".."}, {"reset-key", "a/b"}, {"list", "extra"}} {
		_, err := controlRequest(t.Context(), cfg, args)
		require.ErrorIs(t, err, errUsage)
	}
}

func TestListRedactsKeys(t *testing.T) {
	var output bytes.Buffer
	src := strings.NewReader(`{"ingests":[{"id":"a","label":"A","senderKey":"secret","links":{"whep":"private"}}]}`)
	require.NoError(t, listStreams(src, &output))
	require.JSONEq(t, `{"ingests":[{"id":"a","label":"A"}]}`, output.String())
}

func TestControlBind(t *testing.T) {
	for _, tc := range []struct{ bind, host string }{
		{"", "127.0.0.1:7333"},
		{"0.0.0.0", "127.0.0.1:7333"},
		{"::", "[::1]:7333"},
		{"127.0.0.2", "127.0.0.2:7333"},
		{"::1", "[::1]:7333"},
		{"192.168.1.20", "192.168.1.20:7333"},
	} {
		t.Run(tc.bind, func(t *testing.T) {
			cfg := &config.Config{ControlPort: 7333, ControlBind: tc.bind}
			req, err := controlRequest(t.Context(), cfg, []string{statsCommand})
			require.NoError(t, err)
			require.Equal(t, tc.host, req.URL.Host)
		})
	}
}
