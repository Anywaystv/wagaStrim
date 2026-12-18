// SPDX-FileCopyrightText: 2026 wagaStrim contributors
// SPDX-License-Identifier: MIT

package relay

import (
	"testing"

	"github.com/pion/rtp"
	"github.com/stretchr/testify/require"
)

func TestH264ParameterSet(t *testing.T) {
	t.Parallel()

	for _, kind := range []byte{h264SPS, h264PPS} {
		var params h264ParameterSet
		var packets []*rtp.Packet
		write := func(pkt *rtp.Packet) { packets = append(packets, pkt) }
		params.push(packet(65534, 10, 0x7c, 0x80|kind, 1), write)
		params.push(packet(65535, 10, 0x7c, kind, 2), write)
		require.Empty(t, packets)
		params.push(packet(0, 10, 0x7c, 0x40|kind, 3), write)
		require.Len(t, packets, 3)

		for _, pkt := range packets[:2] {
			wire, err := pkt.Marshal()
			require.NoError(t, err)
			var decoded rtp.Packet
			require.NoError(t, decoded.Unmarshal(wire))
			require.True(t, decoded.Padding)
			require.Empty(t, decoded.Payload)
		}
		require.Equal(t, uint16(65534), packets[0].SequenceNumber)
		require.Equal(t, uint16(65535), packets[1].SequenceNumber)
		require.Zero(t, packets[2].SequenceNumber)
		require.Equal(t, []byte{0x60 | kind, 1, 2, 3}, packets[2].Payload)
	}
}

func TestH264ParameterSetPassThrough(t *testing.T) {
	t.Parallel()

	for name, next := range map[string]*rtp.Packet{
		"gap":        packet(3, 10, 0x7c, 0x47, 2),
		"priority":   packet(2, 10, 0x5c, 0x47, 2),
		"new start":  packet(2, 10, 0x7c, 0x87, 2),
		"timestamp":  packet(2, 11, 0x7c, 0x47, 2),
		"type":       packet(2, 10, 0x7c, 0x48, 2),
		"truncated":  packet(2, 10, 0x7c),
		"slice":      packet(2, 10, 0x65, 2),
		"oversized":  packet(2, 10, append([]byte{0x7c, 0x47}, make([]byte, 1200)...)...),
		"incomplete": packet(2, 10, 0x7c, 7, 2),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			first := packet(1, 10, 0x7c, 0x87, 1)
			want := []*rtp.Packet{first.Clone(), next.Clone()}
			var got []*rtp.Packet
			write := func(pkt *rtp.Packet) { got = append(got, pkt) }
			var params h264ParameterSet
			params.push(first, write)
			params.push(next, write)
			params.flush(write)
			require.Equal(t, want, got)
		})
	}
}
