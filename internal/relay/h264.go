// SPDX-FileCopyrightText: 2026 wagaStrim contributors
// SPDX-License-Identifier: MIT

package relay

import "github.com/pion/rtp"

const h264FUHeaderSize = 2

// Chromium needs a complete parameter set to associate an IDR with its SPS.
// Keep one small FU-A chain per video track. Forward other NALs unchanged.
type h264ParameterSet struct {
	fragments []*rtp.Packet
	size      int
}

func (s *h264ParameterSet) flush(write func(*rtp.Packet)) {
	for _, fragment := range s.fragments {
		write(fragment)
	}
	*s = h264ParameterSet{}
}

func (s *h264ParameterSet) push(pkt *rtp.Packet, write func(*rtp.Packet)) {
	payload := pkt.Payload
	if !parameterFragment(payload) {
		if len(s.fragments) != 0 {
			s.flush(write)
		}
		write(pkt)

		return
	}

	if payload[1]&h264FUStartBit != 0 {
		s.flush(write)
	}
	if !s.accepts(pkt) {
		s.flush(write)
		write(pkt)

		return
	}

	s.size += len(payload) - h264FUHeaderSize
	if payload[1]&h264FUEndBit == 0 {
		s.fragments = append(s.fragments, pkt)

		return
	}

	s.join(pkt, write)
}

func (s *h264ParameterSet) join(pkt *rtp.Packet, write func(*rtp.Packet)) {
	// Allocate the NAL only once the entire chain has arrived.
	data := make([]byte, 1, 1+s.size)
	data[0] = pkt.Payload[0]&^h264TypeMask | pkt.Payload[1]&h264TypeMask

	// Preserve sequence numbers so receivers do not NACK the joined fragments.
	for _, fragment := range s.fragments {
		data = append(data, fragment.Payload[h264FUHeaderSize:]...)
		padding := rtp.Packet{Header: fragment.Header}
		padding.Padding = true
		padding.Header.PaddingSize = 1
		write(&padding)
	}
	pkt.Payload = append(data, pkt.Payload[h264FUHeaderSize:]...)
	*s = h264ParameterSet{}
	write(pkt)
}

func parameterFragment(payload []byte) bool {
	if len(payload) <= h264FUHeaderSize || payload[0]&h264TypeMask != h264FUA {
		return false
	}
	kind := payload[1] & h264TypeMask
	flags := payload[1] & (h264FUStartBit | h264FUEndBit)

	return (kind == h264SPS || kind == h264PPS) && flags != h264FUStartBit|h264FUEndBit
}

func (s *h264ParameterSet) accepts(pkt *rtp.Packet) bool {
	// Leave room for RTP extensions and SRTP. Pass oversized chains through.
	const (
		maxPayload   = 1100
		maxFragments = 32
	)
	if len(s.fragments) >= maxFragments {
		return false
	}
	if 1+s.size+len(pkt.Payload)-h264FUHeaderSize > maxPayload {
		return false
	}
	if pkt.Marker && pkt.Payload[1]&h264FUEndBit == 0 {
		return false
	}
	if len(s.fragments) == 0 {
		return pkt.Payload[1]&h264FUStartBit != 0
	}

	return consecutiveFragments(s.fragments[len(s.fragments)-1], pkt)
}

func consecutiveFragments(last, pkt *rtp.Packet) bool {
	return last.SSRC == pkt.SSRC && last.Timestamp == pkt.Timestamp && last.SequenceNumber+1 == pkt.SequenceNumber &&
		last.Payload[0] == pkt.Payload[0] && last.Payload[1]&h264TypeMask == pkt.Payload[1]&h264TypeMask
}
