![WagaStrim banner](wagastrimheader.png)

# WagaStrim (Experimental)

Send a phone camera to OBS over WHIP and WHEP. WagaStrim runs on your computer
or server, buffers the incoming stream, and forwards it without re-encoding.
Built with [Pion WebRTC](https://github.com/pion/webrtc).

WagaStrim is experimental. Test your sender, receiver and network before relying
on it for a live broadcast.

## Install

Build from source on macOS, Windows or Linux. Install
[Go 1.26.6 or newer](https://go.dev/dl/), download this repository using
**Code > Download ZIP**, and extract it. Open a terminal in the extracted folder:

```sh
go build -tags notray -o bin/ ./cmd/wagastrim
```

Start it with the command for your system:

| System | Command |
| --- | --- |
| macOS / Linux | `./bin/wagastrim -headless` |
| Windows PowerShell | `.\bin\wagastrim.exe -headless` |

Open **http://127.0.0.1:7330** on the same machine, or use an SSH tunnel for a remote
server. Keep the terminal open while streaming; Ctrl+C stops WagaStrim.
This build uses a web dashboard instead of a tray icon.

## Connect your camera

1. Add a camera in WagaStrim. Start with **H.264 video and Opus audio** in Moblin.
2. Copy the **sender link** (WHIP) into Moblin. On the same Wi-Fi, replace the link's
   host with a local IP shown by **Check**, keeping its port and key.
3. Copy the **receiver link** (the WHEP preview page) into an OBS **Browser Source**. Enable
   **Control audio via OBS** and disable **Shutdown source when not visible**.

Allow these ports through your server or computer's firewall. For a phone on cellular,
use the public IP and, if behind a router, forward the ports to your server or computer:

| Port | Purpose |
| --- | --- |
| TCP 7331 | WHIP/WHEP connection setup |
| UDP 7332 | Live audio and video |

The settings page on TCP 7330 stays local; do not forward it. **Check** finds
addresses but cannot confirm port forwarding. Test with phone Wi-Fi turned off.
Keep your stream keys and public IP off your broadcast.

## Compatibility

H.265 and AV1 can be enabled per camera, but both the sender and receiver must
support the chosen codec over WebRTC.

Audio follows the sender automatically: Opus or experimental AAC. AAC is
forwarded unchanged and needs an AAC-capable WHEP receiver; the built-in player
and OBS Browser Source need Opus. No audio converter or FFmpeg is included.

Optional Waga bonding and packet recovery require a compatible sender, such as
Moblin with WagaWebRTC. Ordinary WHIP senders can connect without those features.

## Delay and catch-up

New cameras start with a 2000 ms buffer, adjustable from 0 to 10000 ms. More
buffer can absorb short interruptions at the cost of extra viewing delay.
It cannot compensate for a connection that is consistently too slow.

**Dynamic delay is off by default.** Enable **Adjust delay automatically** for
a camera to add buffer when packets arrive late, then gradually return to its
normal delay. Audio and video adjust together.

- **Maximum delay** defaults to 10000 ms and cannot be below the normal delay.
- **Automatic catch-up speed** is on by default, with playback up to 1.2x.
  Turn it off to choose a manual limit of 1 to 200 ms of delay removed per second;
  the saved default is 10 ms/s.
- **Jump back if the maximum is exceeded** is on by default. It skips content
  and may pause while waiting for a keyframe. Turn it off to stop growing the
  target at the maximum; packets may still arrive late.

Smooth catch-up uses the built-in receiver page with H.264, H.265 or AV1 and
Opus. It needs a browser with WebCodecs, MediaSource and WebRTC encoded
transforms, using **localhost or HTTPS**. An HTTP link to a LAN or public IP
does not provide these secure-context APIs. Unsupported browsers use standard
playback with a notice; other WHEP receivers may stutter during catch-up.
See [HTTPS setup](#https) for remote playback.

The maximum limits the relay's buffer target, not total viewing latency. The
built-in smooth player normally adds about half a second of buffering.
Changing speed, maximum or jump settings applies live. Switching dynamic delay
on or off reconnects the built-in player.

Cameras in a **Sync group** share the largest configured normal delay in that
group. Dynamic delay is paused while grouped and resumes with its saved
settings when the camera leaves.

See the [dynamic-delay guide](internal/dynamicdelay/README.md) for recovery
details and test limits. Phone/OBS synchronization with smooth catch-up still
needs verification; test your setup before broadcasting.

## Ingests mode

Run one headless server for multiple OBS publishers. Each stream has its own
WHIP input, WHEP receiver key and live stats. The normal desktop launch stays
available. Both modes use the same config, so run one at a time.

```sh
wagastrim ingests serve
```

Open the dashboard on the server at `http://127.0.0.1:7330`. In another
terminal under the same account, run the following commands. Treat the output
of `add` and `reset-key` as private.

```sh
wagastrim ingests add "West 1"
wagastrim ingests add "West 2"
wagastrim ingests list
wagastrim ingests stats
```

For internet use, configure [HTTPS](#https) and allow UDP 7332 for media.
Behind a TLS reverse proxy, use
`wagastrim ingests serve -public-url https://east.example.com` to save the
public origin for generated links. Proxy signaling to TCP 7331, keep request
paths out of logs and set `icePublicIPs` if behind NAT. The flag only sets
the advertised URL. It does not configure TLS or firewall rules.

In OBS choose WHIP, paste the returned `links.whip` into Server and leave
Bearer Token empty. Alternatively use `https://east.example.com/whip` and
put `senderKey` in Bearer Token. Give viewers the player link or receiver key.

The first Ingests launch saves a new control token and binds the API to
127.0.0.1 if no token exists. Existing API settings are preserved. CLI commands
use the saved token, control port and bind address. Wildcard binds use loopback. For daemon TLS set
`publicHost` to the certificate hostname. Keep the API private.

Automation can use the [control API](docs/API.html). Send the control token
as a bearer credential to `POST /control/ingests` with `{"label":"West 1"}`
to generate a new pair of keys. The API list includes private keys. CLI
`list` shows only IDs and names. Use `wagastrim ingests reset-key ID` to
replace the sender key or `wagastrim ingests remove ID` to revoke both keys.
Both disconnect the selected stream. Open dashboards disable stale links on
the next poll. Select **Refresh links** to load replacements.

### Forward to Twitch from Europe

Use the same binary on the EU host with FFmpeg on PATH. The worker pulls
H.264 and Opus over WHEP from US East. FFmpeg on the EU host copies the video,
converts Opus to AAC and publishes over RTMPS. The US server only relays RTP.
Use OBS WHIP with H.264, Opus and a two-second keyframe interval. Configure
the encoder for Twitch because the relay preserves the input resolution
and video bitrate.

In Bash, enter the US stream’s `receiverKey` and your Twitch stream key at
the prompts. Replace the hosts with the US signaling origin and the RTMPS
ingest endpoint you choose in Europe. Keep keys out of both URLs.

```bash
read -rsp 'US receiver key: ' WAGA_RECEIVER_KEY && echo
read -rsp 'Twitch stream key: ' WAGA_STREAM_KEY && echo
WAGA_RECEIVER_KEY="$WAGA_RECEIVER_KEY" WAGA_STREAM_KEY="$WAGA_STREAM_KEY" \
  wagastrim ingests forward -source https://east.example.com \
  -output rtmps://eu.example.com:443/app -port 18000
```

Run one worker per destination. Use 18010 for the next stream, then 18020.
Each worker uses five loopback UDP ports starting at the selected multiple
of ten. Only local tests may use HTTP or RTMP on a loopback IP. The worker
retries every five seconds when disconnected. Stop it with Ctrl+C.

The EU host needs no control token. Run workers under a dedicated account
on a trusted host. FFmpeg publishes to a temporary loopback RTMP listener.
The worker sends the stream key directly in the remote RTMP publish command.
It never puts the key in FFmpeg arguments or a preset file. Test with your intended
service before broadcasting. The dashboard reports incoming streams, so
verify delivery separately at the destination.

## Optional configuration

WagaStrim creates `config.json` on first start and logs its location. Stop the
server before editing it. Add the fields below to the existing JSON object,
preserving your other settings and `ingests`, then save and restart.

### Control API

The control API lets another app manage cameras and settings. It is not needed
to publish from Moblin or watch a stream.

In **Reachability**, click **Generate control token**, save it in a password
manager, then restart. Or set a password-manager-generated secret of at least
32 characters in the existing config:

```json
{
  "controlToken": "REPLACE_WITH_YOUR_RANDOM_SECRET",
  "controlLan": true,
  "controlRemote": true
}
```

The connecting app sends the secret as `Authorization: Bearer YOUR_SECRET`
to TCP 7333. This token is separate from camera stream keys.
Without `controlToken`, the control API stays off.
With a token, remote dashboards are allowed by default. Set `controlRemote: false`
to refuse internet clients. Restrict TCP 7333 by firewall and use HTTPS or a VPN.

The **Local access** and **Remote access** dashboard toggles apply immediately.
Both off means this machine only. They do not change streaming/preview access or
open firewall/router ports. Set `controlBind` to a LAN or VPN IP to restrict the
listener.

Open **API Guide** in the dashboard for token setup, camera keys, streaming links
and request examples. It is available offline at
`http://127.0.0.1:7330/api-guide` ([source](docs/API.html)).

### HTTPS

HTTP is the default and exposes keys/tokens to anyone observing the connection.
For HTTPS, add these fields using your hostname and trusted certificate files:

```json
{
  "publicHost": "stream.example.com",
  "tlsCert": "/path/to/fullchain.pem",
  "tlsKey": "/path/to/privkey.pem"
}
```

Restart. Moblin links use `whips://`; receiver links and other WHIP clients use
`https://`. Ports stay the same; TLS also covers the control API. Restart after
certificate renewal. Remove both TLS fields to return to HTTP.

For a local HTTPS reverse proxy, omit the TLS fields and set `signalBind` to
`127.0.0.1` and `publicUrl` to `https://stream.example.com`. Use HTTPS or an
encrypted VPN for internet access.

## Dashboard statistics

The bitrate in kbps averages incoming audio and video over roughly five seconds.
It continues updating when video pauses but audio is still arriving. A nonzero
bitrate does not mean the picture is moving.

**Late** counts video packets that arrived after their scheduled playback time;
a late packet is not necessarily discarded. **Dropped** counts video packets
discarded by the relay during recovery. These are packet counts, not frame
counts or network-loss totals.

While media is active, the stats row also shows the current **relay delay**.
With dynamic delay enabled, it shows the active catch-up rate in **ms/s** or
whether a jump is waiting for a keyframe. The rate is zero while the relay is
holding or growing the delay, even if a higher catch-up limit is saved.
These values describe relay scheduling; each viewer's browser adds its own
buffering and controls its playback speed. The control API exposes the same
values under `playout`.

The [control API](docs/API.html) also exposes `packetsLost`, Pion's inbound
packet-loss estimate. The built-in dashboard does not display it. RTX recovery
can leave recovered packets counted as lost, so this is not an exact measure
of unrecovered loss or visible playback damage.

## Release packaging

For a distributable headless build, run `sh scripts/build-release.sh` with Go installed.
The archive in `dist/` includes the executable, README and
project/dependency license notices. Set `GOOS` and `GOARCH` to cross-compile.
Keep the notices with the executable when redistributing it.

[Transport and test notes](docs/TRANSPORT.md) | [MIT license](LICENSES/MIT.txt)
