// SPDX-FileCopyrightText: 2026 wagaStrim contributors
// SPDX-License-Identifier: MIT

package forward

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Anywaystv/wagaStrim/internal/relay"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

func local(port int) *net.UDPAddr {
	return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}
}

func listenLocal(port int) (*net.UDPConn, error) {
	return net.ListenUDP("udp4", local(port))
}

func (opts options) command(ctx context.Context, localURL string) *exec.Cmd {
	const sdp = "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=wagaStrim\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n" +
		"m=video %d RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 packetization-mode=1\r\n" +
		"m=audio %d RTP/AVP 111\r\na=rtpmap:111 opus/48000/2\r\n"
	// #nosec G204 -- fixed executable and flags, loopback RTMP URL, no shell.
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-loglevel", "error", "-progress", "pipe:1",
		"-protocol_whitelist", "pipe,udp,rtp", "-localaddr", "127.0.0.1",
		"-analyzeduration", "1000000", "-f", "sdp", "-i", "pipe:0",
		"-map", "0:v:0", "-map", "0:a:0", "-c:v", "copy", "-c:a", "aac", "-b:a", "160k",
		"-f", "flv", "-rw_timeout", "10000000", localURL)
	cmd.Stdin = strings.NewReader(fmt.Sprintf(sdp, opts.port, opts.port+2))
	cmd.Env = []string{}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "WAGA_") && !strings.HasPrefix(entry, "FFREPORT=") {
			cmd.Env = append(cmd.Env, entry)
		}
	}

	return cmd
}

func (opts options) outputMedia(parent context.Context, video, audio *webrtc.TrackRemote, request func()) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	for port := opts.port; port < opts.port+4; port++ {
		probe, err := listenLocal(port)
		if err != nil {
			return err
		}
		_ = probe.Close()
	}
	// A live peer can keep sending unusable packets while the muxer waits for a keyframe.
	watchdog := time.AfterFunc(30*time.Second, cancel)
	defer watchdog.Stop()
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()
	token := rand.Text()
	cmd := opts.command(ctx, "rtmp://"+listener.Addr().String()+"/local/"+token)
	cmd.Stdout = progress{watchdog}
	var logs diagnostics
	cmd.Stderr = &logs
	if err = cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	gate := &startup{ready: time.Now().Add(250 * time.Millisecond)}
	failed := make(chan error, 3)
	go func() { failed <- opts.publishOutput(ctx, listener, token) }()
	go func() { failed <- gate.sendRTP(ctx, video, opts.port, 96) }()
	go func() { failed <- gate.sendRTP(ctx, audio, opts.port+2, 111) }()
	timer := time.AfterFunc(500*time.Millisecond, request)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		err = ctx.Err()
	case err = <-failed:
	case err = <-done:
		if err == nil {
			return errTimeout
		}

		return logs.failure(err)
	}
	cancel()
	<-done
	if errors.Is(err, errLocal) {
		return logs.failure(err)
	}

	return err
}

// Only the payload type changes. Keep the marker bit, sequence number and media clock.
func (gate *startup) sendRTP(ctx context.Context, track *webrtc.TrackRemote, port int, payload byte) error {
	socket, err := listenLocal(0)
	if err != nil {
		return err
	}
	defer func() { _ = socket.Close() }()
	target := local(port)
	buf := make([]byte, 2048)
	var next time.Time
	for ctx.Err() == nil {
		if now := time.Now(); now.After(next) {
			if err = track.SetReadDeadline(now.Add(15 * time.Second)); err != nil {
				return err
			}
			next = now.Add(time.Second)
		}
		size, _, readErr := track.Read(buf)
		if readErr != nil {
			return readErr
		}
		if size < 12 || !gate.allow(buf[:size], payload) {
			continue
		}
		buf[1] = buf[1]&0x80 | payload
		if _, err = socket.WriteToUDP(buf[:size], target); err != nil {
			return err
		}
	}

	return ctx.Err()
}

// Drain both tracks while FFmpeg opens its sockets. Start them together on a decodable frame.
type startup struct {
	ready   time.Time
	started atomic.Bool
}

func (gate *startup) allow(raw []byte, payload byte) bool {
	if gate.started.Load() {
		return true
	}
	if payload != 96 || time.Now().Before(gate.ready) {
		return false
	}
	var packet rtp.Packet
	if packet.Unmarshal(raw) != nil || !relay.H264Keyframe(packet.Payload) {
		return false
	}
	gate.started.Store(true)

	return true
}

type progress struct{ timer *time.Timer }

func (p progress) Write(data []byte) (int, error) {
	p.timer.Reset(30 * time.Second)

	return len(data), nil
}

// Keep a bounded tail. Report only known diagnostics since FFmpeg can echo URLs and input data.
type diagnostics []byte

func (d *diagnostics) Write(p []byte) (int, error) {
	const limit = 4096
	n := len(p)
	if n >= limit {
		*d = append((*d)[:0], p[n-limit:]...)
	} else {
		*d = append((*d)[max(0, len(*d)+n-limit):], p...)
	}

	return n, nil
}

func (d diagnostics) failure(err error) error {
	log := strings.ToLower(string(d))
	for _, cause := range []string{
		"address already in use", "permission denied", "connection refused", "broken pipe",
		"unknown encoder", "unknown decoder", "could not find codec parameters",
		"invalid data found", "error opening input", "error opening output", "conversion failed",
	} {
		if strings.Contains(log, cause) {
			return fmt.Errorf("FFmpeg stopped (%s): %w", cause, err)
		}
	}

	return fmt.Errorf("FFmpeg stopped: %w", err)
}
