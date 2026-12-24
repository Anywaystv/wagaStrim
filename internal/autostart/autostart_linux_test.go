// SPDX-FileCopyrightText: 2026 wagaStrim contributors
// SPDX-License-Identifier: MIT

package autostart

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDisableKeepsRelayRunning(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("PATH", dir)
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, root.Close()) })

	const script = "#!/bin/sh\necho \"$*\" >> \"$XDG_CONFIG_HOME/calls\"\n"
	require.NoError(t, root.WriteFile(serviceManager, []byte(script), 0o700))

	path, err := unitPath()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	require.NoError(t, Disable(t.Context()))
	require.NoFileExists(t, path)

	calls, err := root.ReadFile("calls")
	require.NoError(t, err)
	require.Equal(t, "--user disable wagastrim.service\n--user daemon-reload\n", string(calls))
}
