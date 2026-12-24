// SPDX-FileCopyrightText: 2026 wagaStrim contributors
// SPDX-License-Identifier: MIT

package forward

import (
	"context"
	"errors"
	"net"
	"net/url"
	"time"

	"github.com/bluenviron/gortmplib"
	"github.com/bluenviron/gortmplib/pkg/message"
)

var (
	errPublish = errors.New("RTMP publish failed. Check the destination, TLS trust and stream key")
	errLocal   = errors.New("invalid local FFmpeg publisher")
)

// FFmpeg publishes only to a short-lived loopback listener. The external key
// belongs to the RTMP publish command and never reaches the child process.
func (opts options) publishOutput(ctx context.Context, listener net.Listener, token string) error {
	conn, err := listener.Accept()
	if err != nil {
		return err
	}
	_ = listener.Close()
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	src := &gortmplib.ServerConn{RW: conn}
	if err = src.Initialize(); err != nil {
		return errLocal
	}
	if err = src.AcceptConn(); err != nil || !src.Publish || src.URL.Path != "/local/"+token {
		return errLocal
	}
	if err = src.AcceptAction(); err != nil {
		return errLocal
	}

	return opts.republish(ctx, src)
}

func (opts options) republish(ctx context.Context, src *gortmplib.ServerConn) error {
	dest, err := url.Parse(opts.output)
	if err != nil {
		return errOutput
	}
	dest.Fragment = opts.key
	client := &gortmplib.Client{URL: dest, Publish: true}
	handshake, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err = client.Initialize(handshake); err != nil {
		// Remote errors can quote the publish command.
		return errPublish
	}
	defer client.Close()
	stop := context.AfterFunc(ctx, client.Close)
	defer stop()
	go drainControl(client)

	for {
		msg, readErr := src.Read()
		if readErr != nil {
			return errLocal
		}
		switch msg.(type) {
		case *message.Audio, *message.Video, *message.DataAMF0:
			if err = client.NetConn().SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
				return errPublish
			}
			if err = client.Write(msg); err != nil {
				return errPublish
			}
		}
	}
}

// Reading also lets the RTMP client answer server pings and apply acknowledgements.
func drainControl(client *gortmplib.Client) {
	for {
		if _, err := client.Read(); err != nil {
			client.Close()

			return
		}
	}
}
