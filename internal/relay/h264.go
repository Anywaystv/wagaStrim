// SPDX-FileCopyrightText: 2026 wagaStrim contributors
// SPDX-License-Identifier: MIT

package relay

import "github.com/pion/rtp"

// Chromium needs a complete parameter set to associate an IDR with its SPS.
// Keep one small FU-A chain per video track. Forward other NALs unchanged.
type h264ParameterSet struct {
	fragments []*rtp.Packet
	data      []byte
}

func (s *h264ParameterSet) flush(write func(*rtp.Packet)) {
	for _, fragment := range s.fragments {
		write(fragment)
	}
	s.fragments = nil
	s.data = nil
}

func (s *h264ParameterSet) push(pkt *rtp.Packet, write func(*rtp.Packet)) {
	payload := pkt.Payload
	if !parameterFragment(payload) {
		s.flush(write)
		write(pkt)

		return
	}

	header := payload[0]&0xe0 | payload[1]&h264TypeMask
	end := payload[1]&h264FUEndBit != 0
	if payload[1]&h264FUStartBit != 0 {
		s.flush(write)
		s.data = []byte{header}
	}

	if !s.accepts(pkt, header) {
		s.flush(write)
		write(pkt)

		return
	}
	s.data = append(s.data, payload[2:]...)
	if !end {
		s.fragments = append(s.fragments, pkt)

		return
	}

	// Preserve sequence numbers so receivers do not NACK the joined fragments.
	for _, fragment := range s.fragments {
		padding := rtp.Packet{Header: fragment.Header}
		padding.Padding = true
		padding.Header.PaddingSize = 1
		write(&padding)
	}
	s.fragments = nil
	pkt.Payload = s.data
	s.data = nil
	write(pkt)
}

func parameterFragment(payload []byte) bool {
	if len(payload) < 3 || payload[0]&h264TypeMask != h264FUA {
		return false
	}
	kind := payload[1] & h264TypeMask
	flags := payload[1] & (h264FUStartBit | h264FUEndBit)

	return (kind == h264SPS || kind == h264PPS) && flags != h264FUStartBit|h264FUEndBit
}

func (s *h264ParameterSet) accepts(pkt *rtp.Packet, header byte) bool {
	// Leave room for RTP extensions and SRTP. Pass oversized chains through.
	const (
		maxPayload   = 1100
		maxFragments = 32
	)
	if len(s.fragments) >= maxFragments {
		return false
	}
	if len(s.data) == 0 || s.data[0] != header || len(s.data)+len(pkt.Payload)-2 > maxPayload {
		return false
	}
	if pkt.Marker && pkt.Payload[1]&h264FUEndBit == 0 {
		return false
	}
	if len(s.fragments) == 0 {
		return true
	}
	last := s.fragments[len(s.fragments)-1]

	return last.SSRC == pkt.SSRC && last.Timestamp == pkt.Timestamp && last.SequenceNumber+1 == pkt.SequenceNumber
}
