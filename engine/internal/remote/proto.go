package remote

import (
	"encoding/binary"
	"errors"
)

// The little of Protocol Buffers that Google TV needs.

type message []byte

func (m message) number(field int, value uint64) message {
	m = binary.AppendUvarint(m, uint64(field)<<3)
	return binary.AppendUvarint(m, value)
}

func (m message) bytes(field int, value []byte) message {
	m = binary.AppendUvarint(m, uint64(field)<<3|2)
	m = binary.AppendUvarint(m, uint64(len(value)))
	return append(m, value...)
}

func (m message) text(field int, value string) message { return m.bytes(field, []byte(value)) }

type fields struct {
	numbers map[int]uint64
	parts   map[int][]byte
}

func (f fields) has(field int) bool { _, ok := f.parts[field]; return ok }

// inside reads a message within this one; a missing one is empty.
func (f fields) inside(field int) fields { in, _ := parse(f.parts[field]); return in }

var errBadMessage = errors.New("the TV sent something unreadable")

func parse(data []byte) (fields, error) {
	f := fields{map[int]uint64{}, map[int][]byte{}}
	for len(data) > 0 {
		tag, n := binary.Uvarint(data)
		if n <= 0 {
			return f, errBadMessage
		}
		data = data[n:]
		field := int(tag >> 3)
		switch tag & 7 {
		case 0:
			value, n := binary.Uvarint(data)
			if n <= 0 {
				return f, errBadMessage
			}
			f.numbers[field] = value
			data = data[n:]
		case 1, 5:
			size := 8
			if tag&7 == 5 {
				size = 4
			}
			if len(data) < size {
				return f, errBadMessage
			}
			data = data[size:]
		case 2:
			size, n := binary.Uvarint(data)
			if n <= 0 || size > uint64(len(data)-n) {
				return f, errBadMessage
			}
			f.parts[field] = data[n : n+int(size)]
			data = data[n+int(size):]
		default:
			return f, errBadMessage
		}
	}
	return f, nil
}
