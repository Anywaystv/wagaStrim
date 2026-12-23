// SPDX-FileCopyrightText: 2026 wagaStrim contributors
// SPDX-License-Identifier: MIT

// Package config holds the on-disk settings and the ingest list. The file is the
// only mutable state the daemon keeps; everything else is derived at startup.
package config

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/Anywaystv/wagaStrim/internal/dynamicdelay"
)

// Delay bounds are independent of the initial buffer for a new camera.
const (
	DelayFloorMS   = 0
	DelayDefaultMS = 2000
	DelayMaxMS     = 10000
)

// Version is the schema version written to new files.
const Version = 1

// Default ports. Media and signaling are forwarded; the UI never leaves loopback.
// Control binds only where a deployment configured a token, and belongs behind a
// firewall rule as well as behind that token.
const (
	DefaultMediaPort   = 7332
	DefaultSignalPort  = 7331
	DefaultUIPort      = 7330
	DefaultControlPort = 7333
)

// Codec identifiers as they appear in the config file and the UI.
const (
	CodecH264 = "h264"
	CodecH265 = "h265"
	CodecAV1  = "av1"
)

// AllCodecs is every video codec the relay can carry, in preference order.
func AllCodecs() []string {
	return []string{CodecH264, CodecH265, CodecAV1}
}

// CodecLabelOf is how a negotiated RTP mime type is written for a person, so
// what a phone actually picked can be reported without the config package
// taking a dependency on the media stack. An empty return is a codec the relay
// never registered, which no negotiation can settle on.
func CodecLabelOf(mimeType string) string {
	for _, name := range AllCodecs() {
		if strings.EqualFold(mimeType, "video/"+name) {
			return CodecLabel(name)
		}
	}

	return ""
}

// CodecLabel is how one of the identifiers above is written for a person.
func CodecLabel(name string) string {
	switch name {
	case CodecH264:
		return "H.264"
	case CodecH265:
		return "H.265"
	case CodecAV1:
		return "AV1"
	default:
		return ""
	}
}

// Ingest is one camera: a link pair, a codec set, and a playout target.
type Ingest struct {
	dynamicdelay.Options
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	SenderKey   string   `json:"senderKey"`
	ReceiverKey string   `json:"receiverKey"`
	Codecs      []string `json:"codecs"`
	DelayMS     int      `json:"delayMs"`
	SyncGroup   string   `json:"syncGroup,omitempty"`
}

// Config is the whole persisted state.
type Config struct {
	IngestsMode bool   `json:"-"`
	Version     int    `json:"version"`
	PublicHost  string `json:"publicHost"`
	// Only refresh a host that still matches the last automatic discovery.
	DiscoveredHost string `json:"discoveredHost,omitempty"`
	// Bind addresses can restrict signaling and control to a LAN or VPN interface.
	SignalBind    string `json:"signalBind,omitempty"`
	ControlBind   string `json:"controlBind,omitempty"`
	ControlLAN    *bool  `json:"controlLan,omitempty"`
	ControlRemote *bool  `json:"controlRemote,omitempty"`
	TLSCert       string `json:"tlsCert,omitempty"`
	TLSKey        string `json:"tlsKey,omitempty"`
	// PublicURL is the HTTPS origin of a local reverse proxy.
	PublicURL string `json:"publicUrl,omitempty"`
	// ICEPublicIPs are addresses reached through a 1:1 UDP port forward.
	// Legacy public/local entries are accepted, but only the public half is
	// advertised. Local candidates remain available for nearby subscribers.
	ICEPublicIPs []string `json:"icePublicIPs,omitempty"`
	MediaPort    int      `json:"mediaPort"`
	SignalPort   int      `json:"signalPort"`
	UIPort       int      `json:"uiPort"`
	Autostart    bool     `json:"autostart"`

	// ControlToken turns the control listener on. Empty means a deployment owns
	// nothing here and the listener never binds, which is every desktop install.
	ControlToken string `json:"controlToken,omitempty"`
	ControlPort  int    `json:"controlPort,omitempty"`

	// FloorMS lets deployments impose a higher minimum. Unset allows zero delay.
	FloorMS *int     `json:"delayFloorMs,omitempty"`
	Ingests []Ingest `json:"ingests"`

	// The settings page mutates this while the public signaling listener reads
	// it, on separate listeners and separate goroutines.
	mu   sync.RWMutex
	path string
}

// SetPublicHost records a discovered address. The reachability handler writes
// this while the page renderer and the link builder are reading it.
func (c *Config) SetPublicHost(host string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.PublicHost == host || (c.PublicHost != "" && c.PublicHost != c.DiscoveredHost) {
		return nil
	}

	previous, discovered := c.PublicHost, c.DiscoveredHost
	c.PublicHost, c.DiscoveredHost = host, host
	if err := c.saveLocked(); err != nil {
		c.PublicHost, c.DiscoveredHost = previous, discovered

		return err
	}

	return nil
}

// SetAutostart records the toggle. The platform is the authority on whether the
// entry exists; this is only what the page shows before it asks.
func (c *Config) SetAutostart(on bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	previous := c.Autostart
	c.Autostart = on
	if err := c.saveLocked(); err != nil {
		c.Autostart = previous

		return err
	}

	return nil
}

// Host returns the public address, or an empty string if none is known yet.
func (c *Config) Host() string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return c.PublicHost
}

// Path returns the file this config was loaded from.
func (c *Config) Path() string {
	return c.path
}

// Load reads the config, creating it with defaults when absent. Values outside
// their permitted range are corrected in memory and written back on the next
// save, so hand-editing the file cannot put the daemon into an invalid state.
func Load() (*Config, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrLocateConfig, err)
	}

	path := filepath.Join(dir, "wagastrim", "config.json")

	cfg := &Config{
		Version:     Version,
		MediaPort:   DefaultMediaPort,
		SignalPort:  DefaultSignalPort,
		UIPort:      DefaultUIPort,
		ControlPort: DefaultControlPort,
		path:        path,
	}

	raw, err := os.ReadFile(path) //nolint:gosec // path is derived from os.UserConfigDir.
	if os.IsNotExist(err) {
		return cfg, cfg.Save()
	}

	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrReadConfig, err)
	}

	if err := json.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrParseConfig, err)
	}

	if cfg.Version > Version {
		return nil, fmt.Errorf("%w: file is v%d, this build understands v%d",
			ErrFutureConfig, cfg.Version, Version)
	}

	cfg.path = path
	cfg.normalise()

	return cfg, nil
}

// normalise clamps every field the file could have carried out of range.
func (c *Config) normalise() {
	c.Version = Version

	if c.MediaPort == 0 {
		c.MediaPort = DefaultMediaPort
	}

	if c.SignalPort == 0 {
		c.SignalPort = DefaultSignalPort
	}

	if c.UIPort == 0 {
		c.UIPort = DefaultUIPort
	}

	if c.ControlPort == 0 {
		c.ControlPort = DefaultControlPort
	}

	if c.FloorMS != nil {
		floor := clampFloor(c.FloorMS)
		c.FloorMS = &floor
	}

	for idx := range c.Ingests {
		ing := &c.Ingests[idx]
		ing.DelayMS = c.clampDelay(ing.DelayMS)
		ing.Options = ing.Options.Normalize(ing.DelayMS)

		ing.Codecs = keepCodecs(ing.Codecs)
	}
}

// clampFloor retains explicit deployment limits within the supported range.
func clampFloor(floorMS *int) int {
	if floorMS == nil {
		return DelayFloorMS
	}

	return min(DelayMaxMS, max(0, *floorMS))
}

// clampDelay applies the same bounds to loaded settings and API updates.
func (c *Config) clampDelay(delayMS int) int {
	return min(DelayMaxMS, max(clampFloor(c.FloorMS), delayMS))
}

// Save writes the config through a temporary file and a rename, so a crash
// mid-write cannot leave a truncated file behind.
func (c *Config) Save() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.saveLocked()
}

// saveLocked is Save for callers that already hold the write lock.
func (c *Config) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		return fmt.Errorf("%w: %w", ErrWriteConfig, err)
	}

	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrWriteConfig, err)
	}

	file, err := os.CreateTemp(filepath.Dir(c.path), ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrWriteConfig, err)
	}
	tmp := file.Name()
	defer func() { _ = os.Remove(tmp) }()
	if _, err = file.Write(append(raw, '\n')); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrWriteConfig, err)
	}
	if closeErr != nil {
		return fmt.Errorf("%w: %w", ErrWriteConfig, closeErr)
	}
	if err := os.Rename(tmp, c.path); err != nil {
		return fmt.Errorf("%w: %w", ErrWriteConfig, err)
	}

	return nil
}

// AddIngest appends a camera with a fresh key pair and saves.
func (c *Config) AddIngest(label string) (Ingest, error) {
	senderKey, err := newKey(SenderPrefix)
	if err != nil {
		return Ingest{}, err
	}

	receiverKey, err := newKey(ReceiverPrefix)
	if err != nil {
		return Ingest{}, err
	}

	id, err := newKey("")
	if err != nil {
		return Ingest{}, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.Ingests = append(c.Ingests, Ingest{
		ID:          id,
		Label:       label,
		SenderKey:   senderKey,
		ReceiverKey: receiverKey,
		Codecs:      []string{CodecH264},
		DelayMS:     c.clampDelay(DelayDefaultMS),
		Options:     (dynamicdelay.Options{}).Normalize(c.clampDelay(DelayDefaultMS)),
	})

	if err := c.saveLocked(); err != nil {
		c.Ingests = c.Ingests[:len(c.Ingests)-1]

		return Ingest{}, err
	}

	return c.Ingests[len(c.Ingests)-1], nil
}

// ReplaceIngests installs a deployment-owned list, preserving supplied keys
// across server replacement. It returns IDs whose sessions must close because
// the camera was removed or its keys or codecs changed.
func (c *Config) ReplaceIngests(next []Ingest) ([]string, error) {
	if err := validateIngests(next); err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	stale := staleIngests(c.Ingests, next)
	replacement := make([]Ingest, len(next))

	for idx := range next {
		ing := next[idx]
		ing.Codecs = keepCodecs(ing.Codecs)
		ing.DelayMS = c.clampDelay(ing.DelayMS)
		ing.Options = ing.Options.Normalize(ing.DelayMS)
		replacement[idx] = ing
	}

	previous := c.Ingests
	c.Ingests = replacement
	if err := c.saveLocked(); err != nil {
		c.Ingests = previous

		return nil, err
	}

	return stale, nil
}

// validateIngests rejects a list that could not be resolved unambiguously.
func validateIngests(list []Ingest) error {
	seen := make(map[string]struct{}, len(list)*3)

	for idx := range list {
		ing := list[idx]

		if ing.ID == "" {
			return fmt.Errorf("%w: position %d", ErrBadIngest, idx)
		}

		if _, repeated := seen[ing.ID]; repeated {
			return fmt.Errorf("%w: %s", ErrBadIngest, ing.ID)
		}

		seen[ing.ID] = struct{}{}

		if !validKey(SenderPrefix, ing.SenderKey) || !validKey(ReceiverPrefix, ing.ReceiverKey) {
			return fmt.Errorf("%w: on ingest %s", ErrBadKey, ing.ID)
		}

		for _, key := range []string{ing.SenderKey, ing.ReceiverKey} {
			if _, repeated := seen[key]; repeated {
				return fmt.Errorf("%w: on ingest %s", ErrDuplicateKey, ing.ID)
			}

			seen[key] = struct{}{}
		}
	}

	return nil
}

// staleIngests finds removed cameras and changes requiring renegotiation.
func staleIngests(current, next []Ingest) []string {
	stale := make([]string, 0, len(current))

	for _, was := range current {
		idx := slices.IndexFunc(next, func(ing Ingest) bool { return ing.ID == was.ID })
		if idx < 0 {
			stale = append(stale, was.ID)

			continue
		}
		now := next[idx]
		if now.SenderKey != was.SenderKey || now.ReceiverKey != was.ReceiverKey ||
			!slices.Equal(keepCodecs(now.Codecs), was.Codecs) {
			stale = append(stale, was.ID)
		}
	}

	return stale
}

// RemoveIngest drops a camera, revoking both of its keys.
func (c *Config) RemoveIngest(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	for idx := range c.Ingests {
		if c.Ingests[idx].ID != id {
			continue
		}

		previous := c.Ingests
		c.Ingests = slices.Delete(slices.Clone(previous), idx, idx+1)
		if err := c.saveLocked(); err != nil {
			c.Ingests = previous

			return err
		}

		return nil
	}

	return fmt.Errorf("%w: %s", ErrUnknownIngest, id)
}

// EffectiveDelay is the target a camera actually plays out at. Members of a sync
// group share one target, the largest any member needs, so two cameras on
// screen together do not drift apart. The worst path sets the pace, which is the
// only way they stay aligned.
func (c *Config) EffectiveDelay(id string) int {
	c.mu.RLock()
	defer c.mu.RUnlock()

	own, group := 0, ""

	for idx := range c.Ingests {
		if c.Ingests[idx].ID == id {
			own, group = c.Ingests[idx].DelayMS, c.Ingests[idx].SyncGroup

			break
		}
	}

	if group == "" {
		return own
	}

	for idx := range c.Ingests {
		if c.Ingests[idx].SyncGroup == group && c.Ingests[idx].DelayMS > own {
			own = c.Ingests[idx].DelayMS
		}
	}

	return own
}

// GroupPeers lists every camera sharing a target with this one, itself included.
// Changing one member's delay has to retarget the rest.
func (c *Config) GroupPeers(id string) []string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	group := ""

	for idx := range c.Ingests {
		if c.Ingests[idx].ID == id {
			group = c.Ingests[idx].SyncGroup

			break
		}
	}

	if group == "" {
		return []string{id}
	}

	peers := make([]string, 0, len(c.Ingests))

	for idx := range c.Ingests {
		if c.Ingests[idx].SyncGroup == group {
			peers = append(peers, c.Ingests[idx].ID)
		}
	}

	return peers
}

// update applies a change to one camera under the write lock and saves. Every
// setter was the same find-by-id loop around one assignment.
func (c *Config) update(id string, change func(*Ingest)) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	for idx := range c.Ingests {
		if c.Ingests[idx].ID != id {
			continue
		}

		previous := c.Ingests[idx]
		change(&c.Ingests[idx])
		if err := c.saveLocked(); err != nil {
			c.Ingests[idx] = previous

			return err
		}

		return nil
	}

	return fmt.Errorf("%w: %s", ErrUnknownIngest, id)
}

// SetSyncGroup moves a camera into a named group, or out of one when empty.
func (c *Config) SetSyncGroup(id, group string) error {
	return c.update(id, func(ing *Ingest) { ing.SyncGroup = group })
}

// SetLabel renames a camera. The label is how someone tells four masked links
// apart, so it has to be editable after the fact.
func (c *Config) SetLabel(id, label string) error {
	return c.update(id, func(ing *Ingest) { ing.Label = label })
}

// SetCodecs records which video codecs a camera offers. An empty set would
// negotiate nothing, so H.264 is restored rather than leaving a dead camera:
// every phone can send it, which makes it the only safe fallback.
func (c *Config) SetCodecs(id string, codecs []string) error {
	keep := keepCodecs(codecs)

	return c.update(id, func(ing *Ingest) { ing.Codecs = keep })
}

// keepCodecs narrows a requested set to the codecs the relay can carry, in
// preference order, and never returns an empty set.
func keepCodecs(codecs []string) []string {
	keep := make([]string, 0, min(len(codecs), len(AllCodecs())))

	for _, name := range AllCodecs() {
		if slices.Contains(codecs, name) {
			keep = append(keep, name)
		}
	}

	if len(keep) == 0 {
		keep = []string{CodecH264}
	}

	return keep
}

// SetDelay clamps to the permitted range and saves.
func (c *Config) SetDelay(id string, delayMS int) error {
	return c.update(id, func(ing *Ingest) {
		ing.DelayMS = c.clampDelay(delayMS)
		ing.Options = ing.Options.Normalize(ing.DelayMS)
	})
}

// SetDynamicDelay saves the optional policy without changing the normal delay.
func (c *Config) SetDynamicDelay(id string, options dynamicdelay.Options) error {
	return c.update(id, func(ing *Ingest) { ing.Options = options.Normalize(ing.DelayMS) })
}

// DelayOptions keeps sync groups on their shared fixed delay.
func (c *Config) DelayOptions(id string) dynamicdelay.Options {
	c.mu.RLock()
	defer c.mu.RUnlock()

	for _, ing := range c.Ingests {
		if ing.ID == id {
			options := ing.Options.Normalize(ing.DelayMS)
			options.Enabled = options.Enabled && ing.SyncGroup == ""

			return options
		}
	}

	return dynamicdelay.Options{}
}

// Role says which half of an ingest a key belongs to.
type Role int

// Key roles. RoleNone means the key matched nothing.
const (
	RoleNone Role = iota
	RoleSender
	RoleReceiver
)

// Resolve finds the ingest a key belongs to and which half it is. Every ingest
// is compared even after a match so the work does not depend on the secret, and
// each comparison is constant time.
func (c *Config) Resolve(key string) (Ingest, Role) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	var (
		found Ingest
		role  = RoleNone
	)

	for idx := range c.Ingests {
		ing := c.Ingests[idx]

		if constantEqual(key, ing.SenderKey) {
			found, role = ing, RoleSender
		}

		if constantEqual(key, ing.ReceiverKey) {
			found, role = ing, RoleReceiver
		}
	}

	return found, role
}

// List returns a copy of the ingest list. Callers iterate the copy, so a camera
// added while a page renders cannot move the slice underneath them.
func (c *Config) List() []Ingest {
	c.mu.RLock()
	defer c.mu.RUnlock()

	out := make([]Ingest, len(c.Ingests))
	copy(out, c.Ingests)

	return out
}

// Floor is the lowest delay this deployment permits, which the settings page
// needs to render a slider that cannot ask for a value it would clamp.
func (c *Config) Floor() int {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return clampFloor(c.FloorMS)
}

// IngestIDs lists every camera identifier, which is what a stats reader needs
// and the only part of the list it may see.
func (c *Config) IngestIDs() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	out := make([]string, len(c.Ingests))

	for idx := range c.Ingests {
		out[idx] = c.Ingests[idx].ID
	}

	return out
}

func constantEqual(lhs, rhs string) bool {
	return subtle.ConstantTimeCompare([]byte(lhs), []byte(rhs)) == 1
}
