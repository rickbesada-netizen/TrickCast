// Package browser shows the phone's screen in any web browser on the same
// network: a page that plays a live fragmented MP4 (H.264) over a WebSocket.
package browser

import (
	"encoding/binary"
	"fmt"
)

func be32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
func be16(v uint16) []byte { return binary.BigEndian.AppendUint16(nil, v) }

func box(kind string, parts ...[]byte) []byte {
	out := append(make([]byte, 4), kind...)
	for _, p := range parts {
		out = append(out, p...)
	}
	binary.BigEndian.PutUint32(out, uint32(len(out)))
	return out
}

func fullBox(kind string, version byte, flags uint32, parts ...[]byte) []byte {
	return box(kind, append([][]byte{be32(uint32(version)<<24 | flags)}, parts...)...)
}

const timescale = 90000

var identity = []byte{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x40, 0, 0, 0}

// splitNALs cuts an Annex B buffer into NAL units without their start codes.
func splitNALs(data []byte) [][]byte {
	var nals [][]byte
	start := -1
	for i := 0; i+2 < len(data); i++ {
		if data[i] != 0 || data[i+1] != 0 || data[i+2] != 1 {
			continue
		}
		if start >= 0 {
			nals = append(nals, trimZeros(data[start:i]))
		}
		start = i + 3
		i += 2
	}
	if start >= 0 && start < len(data) {
		nals = append(nals, data[start:])
	}
	return nals
}

func trimZeros(b []byte) []byte {
	for len(b) > 0 && b[len(b)-1] == 0 {
		b = b[:len(b)-1]
	}
	return b
}

func mimeCodec(sps []byte) string {
	return fmt.Sprintf(`video/mp4; codecs="avc1.%02x%02x%02x"`, sps[1], sps[2], sps[3])
}

func initSegment(sps, pps []byte, width, height int) []byte {
	avcC := box("avcC", []byte{1, sps[1], sps[2], sps[3], 0xff, 0xe1}, be16(uint16(len(sps))), sps, []byte{1}, be16(uint16(len(pps))), pps)
	avc1 := box("avc1", make([]byte, 6), be16(1), make([]byte, 16), be16(uint16(width)), be16(uint16(height)),
		be32(0x480000), be32(0x480000), be32(0), be16(1), make([]byte, 32), be16(24), be16(0xffff), avcC)
	stbl := box("stbl", fullBox("stsd", 0, 0, be32(1), avc1), fullBox("stts", 0, 0, be32(0)), fullBox("stsc", 0, 0, be32(0)),
		fullBox("stsz", 0, 0, be32(0), be32(0)), fullBox("stco", 0, 0, be32(0)))
	minf := box("minf", fullBox("vmhd", 0, 1, make([]byte, 8)), box("dinf", fullBox("dref", 0, 0, be32(1), fullBox("url ", 0, 1))), stbl)
	mdia := box("mdia", fullBox("mdhd", 0, 0, be32(0), be32(0), be32(timescale), be32(0), be16(0x55c4), be16(0)),
		fullBox("hdlr", 0, 0, be32(0), []byte("vide"), make([]byte, 12), []byte("TrickCast\x00")), minf)
	tkhd := fullBox("tkhd", 0, 3, be32(0), be32(0), be32(1), be32(0), be32(0), make([]byte, 16), identity, be32(uint32(width)<<16), be32(uint32(height)<<16))
	mvhd := fullBox("mvhd", 0, 0, be32(0), be32(0), be32(timescale), be32(0), be32(0x10000), be16(0x100), make([]byte, 10), identity, make([]byte, 24), be32(2))
	mvex := box("mvex", fullBox("trex", 0, 0, be32(1), be32(1), be32(0), be32(0), be32(0)))
	return append(box("ftyp", []byte("isom"), be32(0x200), []byte("isomiso2avc1mp41")), box("moov", mvhd, box("trak", tkhd, mdia), mvex)...)
}

// fragment is one frame as a moof and mdat pair.
func fragment(sequence uint32, decodeTime uint64, duration uint32, key bool, nals [][]byte) []byte {
	var sample []byte
	for _, nal := range nals {
		if t := nal[0] & 0x1f; t == 7 || t == 8 || t == 9 {
			continue // parameter sets are in the init segment
		}
		sample = append(append(sample, be32(uint32(len(nal)))...), nal...)
	}
	flags := uint32(0x01010000)
	if key {
		flags = 0x02000000
	}
	build := func(offset uint32) []byte {
		return box("moof", fullBox("mfhd", 0, 0, be32(sequence)), box("traf",
			fullBox("tfhd", 0, 0x20000, be32(1)),
			fullBox("tfdt", 1, 0, binary.BigEndian.AppendUint64(nil, decodeTime)),
			fullBox("trun", 0, 0x701, be32(1), be32(offset), be32(duration), be32(uint32(len(sample))), be32(flags))))
	}
	moof := build(uint32(len(build(0)) + 8))
	return append(moof, box("mdat", sample)...)
}
