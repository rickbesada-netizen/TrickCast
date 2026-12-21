package gcast

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
)

// Cast Streaming on the wire. Each frame is encrypted whole with AES-128-CTR and
// cut into RTP packets with a 7-byte Cast header (flags, frame id, packet id,
// last packet id, referenced frame id). The receiver answers with RTCP.
const (
	rtpHeader  = 12
	castHeader = 7
	maxPayload = 1500 - 28 - rtpHeader - castHeader - 4

	videoClock = 90000
	audioClock = 48000

	allPackets = 0xffff
	lastPacket = 0xfffe

	ntpEpoch = 2208988800
)

type frameCipher struct {
	block cipher.Block
	mask  [16]byte
}

func newFrameCipher(key, mask []byte) (*frameCipher, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return &frameCipher{block: block, mask: [16]byte(mask)}, nil
}

func (f *frameCipher) apply(frameID uint32, data []byte) []byte {
	var nonce [16]byte
	binary.BigEndian.PutUint32(nonce[8:], frameID)
	for i := range nonce {
		nonce[i] ^= f.mask[i]
	}
	out := make([]byte, len(data))
	cipher.NewCTR(f.block, nonce[:]).XORKeyStream(out, data)
	return out
}

// packetize cuts one encrypted frame into packets of nearly equal size.
func packetize(ssrc uint32, payloadType byte, sequence *uint16, frameID, rtpTime uint32, data []byte, key bool) [][]byte {
	count := (len(data) + maxPayload - 1) / maxPayload
	if count == 0 {
		return nil
	}
	size := (len(data) + count - 1) / count
	flags, reference := byte(0x40), frameID-1
	if key {
		flags, reference = 0xc0, frameID
	}
	packets := make([][]byte, 0, count)
	for id := 0; id < count; id++ {
		chunk := data[id*size : min(len(data), (id+1)*size)]
		p := make([]byte, rtpHeader+castHeader, rtpHeader+castHeader+len(chunk))
		p[0], p[1] = 0x80, payloadType
		if id == count-1 {
			p[1] |= 0x80
		}
		binary.BigEndian.PutUint16(p[2:], *sequence)
		*sequence++
		binary.BigEndian.PutUint32(p[4:], rtpTime)
		binary.BigEndian.PutUint32(p[8:], ssrc)
		p[12], p[13] = flags, byte(frameID)
		binary.BigEndian.PutUint16(p[14:], uint16(id))
		binary.BigEndian.PutUint16(p[16:], uint16(count-1))
		p[18] = byte(reference)
		packets = append(packets, append(p, chunk...))
	}
	return packets
}

func senderReport(ssrc uint32, ntp uint64, rtpTime, packets, octets uint32) []byte {
	b := []byte{0x80, 200, 0, 6}
	b = binary.BigEndian.AppendUint32(b, ssrc)
	b = binary.BigEndian.AppendUint64(b, ntp)
	b = binary.BigEndian.AppendUint32(b, rtpTime)
	b = binary.BigEndian.AppendUint32(b, packets)
	return binary.BigEndian.AppendUint32(b, octets)
}

type loss struct {
	frame  byte
	packet uint16
}

type rtcpReport struct {
	receiverSSRC, mediaSSRC uint32
	feedback                bool
	ack                     byte
	losses                  []loss
	later                   []byte // frames past ack that arrived whole
	keyframeWanted          bool
}

func isRTCP(p []byte) bool { return len(p) >= 8 && p[1] >= 194 && p[1] <= 210 }

func parseRTCP(p []byte) rtcpReport {
	var out rtcpReport
	for len(p) >= 4 && p[0]>>6 == 2 {
		size := (int(binary.BigEndian.Uint16(p[2:])) + 1) * 4
		if size > len(p) {
			break
		}
		subtype, kind, body := p[0]&0x1f, p[1], p[4:size]
		p = p[size:]
		if len(body) >= 4 && out.receiverSSRC == 0 {
			out.receiverSSRC = binary.BigEndian.Uint32(body)
		}
		if kind != 206 || len(body) < 8 {
			continue
		}
		out.mediaSSRC = binary.BigEndian.Uint32(body[4:])
		switch subtype {
		case 1:
			out.keyframeWanted = true
		case 15:
			out.parseFeedback(body[8:])
		}
	}
	return out
}

func (r *rtcpReport) parseFeedback(b []byte) {
	if len(b) < 8 || string(b[:4]) != "CAST" {
		return
	}
	r.feedback, r.ack = true, b[4]
	count := int(b[5])
	b = b[8:]
	for ; count > 0 && len(b) >= 4; count-- {
		frame, packet, mask := b[0], binary.BigEndian.Uint16(b[1:]), b[3]
		b = b[4:]
		r.losses = append(r.losses, loss{frame, packet})
		if packet < lastPacket {
			for bit := uint16(0); bit < 8; bit++ {
				if mask>>bit&1 != 0 {
					r.losses = append(r.losses, loss{frame, packet + 1 + bit})
				}
			}
		}
	}
	if len(b) >= 6 && string(b[:4]) == "CST2" {
		for i, bits := range b[6:min(len(b), 6+int(b[5]))] {
			for bit := 0; bit < 8; bit++ {
				if bits>>bit&1 != 0 {
					r.later = append(r.later, byte(int(r.ack)+2+i*8+bit))
				}
			}
		}
	}
}

// expand finds the full frame id closest to near with these low 8 bits.
func expand(low byte, near int64) int64 { return near + int64(int8(low-byte(near))) }
