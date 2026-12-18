// SPDX-FileCopyrightText: 2026 wagaStrim contributors
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	signalpkg "os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Anywaystv/wagaStrim/internal/config"
	"github.com/Anywaystv/wagaStrim/internal/forward"
	"github.com/pion/logging"
)

const commands = `wagastrim ingests serve [-public-url https://host]  Start the headless multi-stream server
wagastrim ingests add "Stream name"  Create a stream and print its private links
wagastrim ingests list              List IDs and names without keys
wagastrim ingests stats             Show live stream statistics
wagastrim ingests reset-key ID      Replace the sender key and print private links
wagastrim ingests remove ID         Disconnect a stream and revoke both keys
wagastrim ingests forward -h        Configure one EU output worker`

var (
	errRequest = errors.New("ingests request failed")
	errUsage   = errors.New(commands)
	errControl = errors.New("control API unavailable; start wagastrim ingests serve first")
)

func usage() {
	fmt.Fprintln(os.Stderr, commands)
	flag.PrintDefaults()
}

func start(args []string, headless bool, log logging.LeveledLogger) error {
	if len(args) == 0 {
		cfg, err := config.Load()
		if err != nil {
			return err
		}

		return run(cfg, headless, log)
	}
	if args[0] != "ingests" || len(args) < 2 {
		return errUsage
	}
	switch args[1] {
	case "help", "-h", "--help":
		usage()

		return nil
	case "forward":
		ctx, stop := signalpkg.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		return forward.Run(ctx, args[2:], log)
	default:
		return ingests(args[1:], log)
	}
}

func ingests(args []string, log logging.LeveledLogger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if args[0] == "serve" {
		return serveIngests(cfg, args[1:], log)
	}

	return manage(cfg, args)
}

func serveIngests(cfg *config.Config, args []string, log logging.LeveledLogger) error {
	flags := flag.NewFlagSet("ingests serve", flag.ContinueOnError)
	flags.StringVar(&cfg.PublicURL, "public-url", cfg.PublicURL, "save the HTTPS origin of your signaling reverse proxy")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}

		return err
	}
	if flags.NArg() != 0 {
		return errUsage
	}
	if err := cfg.ValidateTransport(); err != nil {
		return err
	}
	cfg.IngestsMode = true
	if cfg.Token() == "" {
		// Persist the loopback bind with the new token, including on later desktop launches.
		cfg.ControlBind = "127.0.0.1"
		if _, err := cfg.CreateControlToken(); err != nil {
			return err
		}
	} else if flags.NFlag() > 0 {
		if err := cfg.Save(); err != nil {
			return err
		}
	}

	return run(cfg, true, log)
}

func manage(cfg *config.Config, args []string) error {
	req, err := controlRequest(context.Background(), cfg, args)
	if err != nil {
		return err
	}
	if cfg.Token() == "" {
		return errControl
	}
	// Keep the control token off environment-configured HTTP proxies.
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := http.Client{
		Transport:     transport,
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	// The certificate may be issued to the public hostname.
	if cfg.TLSCert != "" {
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, ServerName: cfg.Host()}
	}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", errControl, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("%w: %s", errRequest, res.Status)
	}
	if args[0] == "list" {
		return listStreams(res.Body, os.Stdout)
	}
	_, err = io.Copy(os.Stdout, res.Body)

	return err
}

func controlRequest(ctx context.Context, cfg *config.Config, args []string) (*http.Request, error) {
	method, path, body, err := route(args)
	if err != nil {
		return nil, err
	}
	scheme := "http"
	if cfg.TLSCert != "" {
		scheme = "https"
	}
	host := cfg.ControlBind
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	endpoint := url.URL{Scheme: scheme, Host: net.JoinHostPort(host, strconv.Itoa(cfg.ControlPort))}

	req, err := http.NewRequestWithContext(ctx, method, endpoint.String()+path, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Token())
	req.Header.Set("Content-Type", "application/json")

	return req, nil
}

func listStreams(src io.Reader, dst io.Writer) error {
	var result struct {
		Ingests []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		} `json:"ingests"`
	}
	if err := json.NewDecoder(src).Decode(&result); err != nil {
		return err
	}

	return json.NewEncoder(dst).Encode(result)
}

func route(args []string) (string, string, string, error) {
	const base = "/control/ingests"
	if len(args) == 1 {
		switch args[0] {
		case "list":
			return http.MethodGet, base, "", nil
		case "stats":
			return http.MethodGet, "/control/stats", "", nil
		}
	}
	if len(args) != 2 {
		return "", "", "", errUsage
	}
	if args[0] == "add" {
		label, err := json.Marshal(args[1])

		return http.MethodPost, base, `{"label":` + string(label) + "}", err
	}

	return streamRoute(args[0], args[1])
}

func streamRoute(action, id string) (string, string, string, error) {
	if id == "" || id == "." || id == ".." || strings.Contains(id, "/") {
		return "", "", "", errUsage
	}
	path := "/control/ingests/" + url.PathEscape(id)
	switch action {
	case "remove":
		return http.MethodDelete, path, "", nil
	case "reset-key":
		return http.MethodPost, path + "/reset-key", "", nil
	default:
		return "", "", "", errUsage
	}
}
