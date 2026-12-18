// SPDX-FileCopyrightText: 2026 wagaStrim contributors
// SPDX-License-Identifier: MIT

// Package forward pulls one wagaStrim stream over WHEP for a Twitch output.
package forward

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/pion/logging"
)

var (
	errSource  = errors.New("use -source https://host and set WAGA_RECEIVER_KEY")
	errOutput  = errors.New("use -output rtmps://host:443/app and set WAGA_STREAM_KEY")
	errPort    = errors.New("choose a free -port divisible by 10 from 1030 to 65530")
	errWHEP    = errors.New("WHEP subscription failed")
	errStream  = errors.New("expected H.264 video and Opus audio")
	errTimeout = errors.New("media timed out")
)

type options struct {
	source, output, receiver, preset string
	port                             int
}

func validEndpoint(raw, scheme, local string) bool {
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil ||
		endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return false
	}
	if endpoint.Scheme == scheme {
		return true
	}
	addr, err := netip.ParseAddr(endpoint.Hostname())

	return err == nil && addr.IsLoopback() && endpoint.Scheme == local
}

func (opts *options) parse(args []string) error {
	flags := flag.NewFlagSet("ingests forward", flag.ContinueOnError)
	flags.StringVar(&opts.source, "source", "", "US origin (HTTPS), set WAGA_RECEIVER_KEY")
	flags.StringVar(&opts.output, "output", "", "RTMPS application URL without key, set WAGA_STREAM_KEY")
	flags.IntVar(&opts.port, "port", 18000, "first loopback UDP port, use 18000, 18010, ...")
	if err := flags.Parse(args); err != nil {
		return err
	}
	opts.source = strings.TrimRight(opts.source, "/")
	opts.output = strings.TrimRight(opts.output, "/")
	opts.receiver = os.Getenv("WAGA_RECEIVER_KEY")
	if flags.NArg() != 0 || !validEndpoint(opts.source, "https", "http") ||
		!regexp.MustCompile(`^r_[0-9a-f]{32}$`).MatchString(opts.receiver) {
		return errSource
	}
	if !validEndpoint(opts.output, "rtmps", "rtmp") {
		return errOutput
	}
	if opts.port < 1030 || opts.port > 65530 || opts.port%10 != 0 {
		return errPort
	}

	return nil
}

// Run keeps a single destination alive independently of other workers.
func Run(ctx context.Context, args []string, log logging.LeveledLogger) error {
	var opts options
	if err := opts.parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}

		return err
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return err
	}
	preset, err := writePreset(os.Getenv("WAGA_STREAM_KEY"))
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(preset) }() //nolint:gosec // Only remove the file created by CreateTemp.
	opts.preset = preset

	lock, err := listenLocal(opts.port + 4)
	if err != nil {
		return fmt.Errorf("%w: %w", errPort, err)
	}
	defer func() { _ = lock.Close() }()
	for ctx.Err() == nil {
		err = opts.session(ctx, log)
		if ctx.Err() != nil {
			break
		}
		log.Warnf("forward: %v; retrying in 5s", err)
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}

	return nil
}
