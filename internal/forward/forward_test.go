// SPDX-FileCopyrightText: 2026 wagaStrim contributors
// SPDX-License-Identifier: MIT

package forward

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bluenviron/gortmplib"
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
	opts := options{key: secret, output: outputURL}
	cmd := opts.command(t.Context(), "rtmp://127.0.0.1:12345/local/test")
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

func TestPublishPath(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	listen := func() net.Listener {
		listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
		require.NoError(t, err)
		context.AfterFunc(ctx, func() { _ = listener.Close() })

		return listener
	}
	local, remote := listen(), listen()
	opts := options{output: "rtmp://" + remote.Addr().String() + "/app", key: "test-key"}
	done := make(chan error, 1)
	go func() { done <- opts.publishOutput(ctx, local, "token") }()
	client := &gortmplib.Client{
		URL:     &url.URL{Scheme: "rtmp", Host: local.Addr().String(), Path: "/local", Fragment: "token"},
		Publish: true,
	}
	require.NoError(t, client.Initialize(ctx))
	defer client.Close()
	conn, err := remote.Accept()
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	server := &gortmplib.ServerConn{RW: conn}
	require.NoError(t, server.Initialize())
	require.NoError(t, server.AcceptConn())
	require.True(t, server.Publish)
	require.Equal(t, "/app/test-key", server.URL.Path)
	require.NoError(t, server.AcceptAction())
	cancel()
	<-done
}

func TestDiagnostics(t *testing.T) {
	var logs diagnostics
	for _, part := range []string{strings.Repeat("x", 8192), "rtmps://host/app/private Unknown enc", "oder abc"} {
		n, err := logs.Write([]byte(part))
		require.NoError(t, err)
		require.Equal(t, len(part), n)
	}
	require.LessOrEqual(t, len(logs), 4096)
	err := logs.failure(errLocal)
	require.ErrorContains(t, err, "unknown encoder")
	require.NotContains(t, err.Error(), "private")
}
