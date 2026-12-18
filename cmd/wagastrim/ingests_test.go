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

func TestControlCommands(t *testing.T) {
	const removeAction = "remove"
	cfg := &config.Config{ControlPort: 7333, ControlToken: "test-admin"}
	for _, tc := range []struct {
		args         []string
		method, path string
	}{
		{[]string{"list"}, "GET", "ingests"},
		{[]string{"stats"}, "GET", "stats"},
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
