// SPDX-FileCopyrightText: 2026 wagaStrim contributors
// SPDX-License-Identifier: MIT

package relay

import (
	"bytes"
	"os/exec"
	"slices"
	"testing"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/stretchr/testify/require"
)

// Decode a real IDR after its FU-A fragments arrive backwards across rollover.
func TestReorderedH264Decodes(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires FFmpeg with libx264")
	}
	encode := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x240",
		"-frames:v", "1", "-c:v", "libx264", "-f", "h264", "pipe:1")
	raw, err := encode.Output()
	require.NoError(t, err)
	payloads := new(codecs.H264Payloader).Payload(300, raw)
	require.Greater(t, len(payloads), 4)
	buf := NewBuffer(0, testClock, "video/H264", nil)
	for i, payload := range slices.Backward(payloads) {
		seq := uint16(i) - 2 //nolint:gosec // Deliberately wrap the RTP sequence.
		pkt := packet(seq, 0, payload...)
		pkt.Marker = i == len(payloads)-1
		buf.Push(pkt)
		if i%3 == 0 {
			buf.Push(pkt)
		}
	}
	buf.Close()
	var stream bytes.Buffer
	var decoder codecs.H264Packet
	for pkt, ok := buf.Pop(); ok; pkt, ok = buf.Pop() {
		data, decodeErr := decoder.Unmarshal(pkt.Payload)
		require.NoError(t, decodeErr)
		stream.Write(data)
	}
	decode := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-xerror", "-f", "h264", "-i", "pipe:0",
		"-f", "null", "-")
	decode.Stdin = &stream
	out, err := decode.CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestReorderedParameterSets(t *testing.T) {
	buf := NewBuffer(0, testClock, "video/H264", nil)
	buf.Push(packet(12, 0, 0x7c, 0x47, 3))
	buf.Push(packet(10, 0, 0x7c, 0x87, 1))
	buf.Push(packet(11, 0, 0x7c, 0x07, 2))
	buf.Close()
	var params h264ParameterSet
	var payload []byte
	for pkt, ok := buf.Pop(); ok; pkt, ok = buf.Pop() {
		params.push(pkt, func(out *rtp.Packet) { payload = out.Payload })
	}
	require.Equal(t, []byte{0x67, 1, 2, 3}, payload)
}

func TestLatePacketFromSlowerPath(t *testing.T) {
	buf := NewBuffer(0, testClock, "video/H264", nil)
	buf.Push(packet(2, 3000, interFrame()...))
	_, ok := buf.Pop()
	require.True(t, ok)
	buf.Push(packet(1, 0, idr()...))
	buf.Push(packet(2, 3000, interFrame()...))
	buf.Close()
	pkt, ok := buf.Pop()
	require.True(t, ok)
	require.EqualValues(t, 1, pkt.SequenceNumber)
	_, ok = buf.Pop()
	require.False(t, ok)
}
