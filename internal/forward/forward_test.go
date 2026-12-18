// SPDX-FileCopyrightText: 2026 wagaStrim contributors
// SPDX-License-Identifier: MIT

package forward

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/pion/webrtc/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	sourceURL = "https://east.example"
	outputURL = "rtmps://eu.example/app"
)

func TestForwardSettings(t *testing.T) {
	t.Setenv("WAGA_RECEIVER_KEY", "r_"+strings.Repeat("a", 32))
	for _, tc := range []struct {
		source, output, port string
		want                 error
	}{
		{sourceURL, "rtmps://eu.example:443/app", "18000", nil},
		{"http://127.0.0.1:7331", "rtmp://127.0.0.1/app", "18010", nil},
		{"http://east.example", outputURL, "18000", errSource},
		{sourceURL, "rtmp://eu.example/app", "18000", errOutput},
		{sourceURL, outputURL, "18002", errPort},
		{sourceURL, outputURL, "65540", errPort},
	} {
		var opts options
		err := opts.parse([]string{"-source", tc.source, "-output", tc.output, "-port", tc.port})
		require.ErrorIs(t, err, tc.want)
	}
}

func TestStreamKeyStaysOutOfCommand(t *testing.T) {
	const secret = "live_123_test"
	t.Setenv("WAGA_STREAM_KEY", secret)
	t.Setenv("WAGA_RECEIVER_KEY", "receiver-secret")
	_, err := writePreset("key\nrtmp_app=other")
	require.ErrorIs(t, err, errOutput)
	preset, err := writePreset(secret)
	require.NoError(t, err)
	defer func() { _ = os.Remove(preset) }()
	content, err := os.ReadFile(preset) //nolint:gosec // Read back our test preset.
	require.NoError(t, err)
	require.Equal(t, "rtmp_playpath="+secret+"\n", string(content))
	opts := options{preset: preset, output: outputURL}
	cmd := opts.command(t.Context())
	require.NotContains(t, cmd.String(), secret)
	require.NotContains(t, strings.Join(cmd.Env, " "), "WAGA_")
	require.Contains(t, cmd.String(), "-c:v copy")
}

func TestStartupWaitsForKeyframe(t *testing.T) {
	var gate startup
	raw := make([]byte, 13)
	raw[0] = 0x80
	raw[12] = 0x41
	require.False(t, gate.allow(raw, 96))
	require.False(t, gate.allow(raw, 111))
	raw[12] = 0x65
	require.True(t, gate.allow(raw, 96))
	require.True(t, gate.allow(raw, 111))
}

func TestFailedAnswerReleasesSubscription(t *testing.T) {
	deleted := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(wri http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodDelete {
			assert.Equal(t, "/whep/resource/abcd", req.URL.Path)
			deleted <- struct{}{}

			return
		}
		assert.Equal(t, "/whep", req.URL.Path)
		assert.Equal(t, "Bearer private", req.Header.Get("Authorization"))
		wri.Header().Set("Location", "/whep/resource/abcd")
		wri.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	conn, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	opts := options{source: srv.URL, receiver: "private"}
	_, err = opts.subscribe(t.Context(), conn)
	require.Error(t, err)
	require.Len(t, deleted, 1)
}
