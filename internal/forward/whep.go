// SPDX-FileCopyrightText: 2026 wagaStrim contributors
// SPDX-License-Identifier: MIT

package forward

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/pion/logging"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

func (opts options) session(parent context.Context, log logging.LeveledLogger) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	conn, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	tracks := make(chan *webrtc.TrackRemote, 2)
	conn.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		select {
		case tracks <- track:
		case <-ctx.Done():
		}
	})
	conn.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed {
			cancel()
		}
	})
	release, err := opts.subscribe(ctx, conn)
	if err != nil {
		return err
	}
	defer release()

	return opts.publish(ctx, conn, tracks, log)
}

func (opts options) subscribe(parent context.Context, conn *webrtc.PeerConnection) (func(), error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeVideo, webrtc.RTPCodecTypeAudio} {
		_, err := conn.AddTransceiverFromKind(kind,
			webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
		if err != nil {
			return nil, err
		}
	}
	offer, err := conn.CreateOffer(nil)
	if err != nil {
		return nil, err
	}
	done := webrtc.GatheringCompletePromise(conn)
	if err = conn.SetLocalDescription(offer); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-done:
	}

	return opts.exchange(ctx, conn)
}

func (opts options) exchange(ctx context.Context, conn *webrtc.PeerConnection) (func(), error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, opts.source+"/whep",
		strings.NewReader(conn.LocalDescription().SDP))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+opts.receiver)
	req.Header.Set("Content-Type", "application/sdp")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusCreated {
		return nil, fmt.Errorf("%w: %s", errWHEP, res.Status)
	}
	location := res.Header.Get("Location")
	release := func() {
		if !strings.HasPrefix(location, "/whep/resource/") {
			return
		}
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		del, buildErr := http.NewRequestWithContext(cleanup, http.MethodDelete, opts.source+location, nil)
		if buildErr != nil {
			return
		}
		if reply, sendErr := client.Do(del); sendErr == nil {
			_ = reply.Body.Close()
		}
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err == nil {
		err = conn.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: string(body)})
	}
	if err != nil {
		release()

		return nil, err
	}

	return release, nil
}

func (opts options) publish(
	ctx context.Context, conn *webrtc.PeerConnection,
	tracks <-chan *webrtc.TrackRemote, log logging.LeveledLogger,
) error {
	var video, audio *webrtc.TrackRemote
	timeout := time.NewTimer(15 * time.Second)
	defer timeout.Stop()
	for video == nil || audio == nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout.C:
			return errTimeout
		case track := <-tracks:
			switch strings.ToLower(track.Codec().MimeType) {
			case "video/h264":
				video = track
			case "audio/opus":
				audio = track
			default:
				return errStream
			}
		}
	}
	log.Infof("received H.264 and Opus; starting output on loopback port %d", opts.port)
	request := func() {
		_ = conn.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: uint32(video.SSRC())}})
	}

	return opts.outputMedia(ctx, video, audio, request)
}
