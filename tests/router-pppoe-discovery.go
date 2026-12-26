// Only discovery frames from the fixed QEMU router on the private link.
package main

import (
	"bytes"
	"encoding/binary"
)

var (
	client    = []byte{2, 4, 0, 0, 2, 1}
	local     = []byte{2, 4, 0, 0, 2, 2}
	broadcast = bytes.Repeat([]byte{255}, 6)
	be        = binary.BigEndian
)

func tag(b []byte, kind uint16, data []byte) []byte {
	b = be.AppendUint16(b, kind)
	b = be.AppendUint16(b, uint16(len(data)))
	return append(b, data...)
}

func response(frame []byte, offered bool) ([]byte, bool) {
	if len(frame) < 20 || !bytes.Equal(frame[6:12], client) || be.Uint16(frame[12:]) != 0x8863 || frame[14] != 0x11 || be.Uint16(frame[16:]) != 0 {
		return nil, false
	}
	n := int(be.Uint16(frame[18:]))
	if n > len(frame)-20 || n > 1400 {
		return nil, false
	}
	accept := frame[15] == 0x19
	if accept {
		if !offered || !bytes.Equal(frame[:6], local) {
			return nil, false
		}
	} else if frame[15] != 9 || !bytes.Equal(frame[:6], broadcast) {
		return nil, false
	}
	var uniq []byte
	service := false
	for b := frame[20 : 20+n]; len(b) > 0; {
		if len(b) < 4 {
			return nil, false
		}
		size := int(be.Uint16(b[2:]))
		if size > len(b)-4 {
			return nil, false
		}
		switch be.Uint16(b) {
		case 0x101:
			if service || size != 0 {
				return nil, false
			}
			service = true
		case 0x103:
			if uniq != nil || size > 128 {
				return nil, false
			}
			uniq = b[4 : 4+size]
		}
		b = b[4+size:]
	}
	if !service {
		return nil, false
	}
	out := make([]byte, 20)
	copy(out, client)
	copy(out[6:], local)
	be.PutUint16(out[12:], 0x8863)
	out[14] = 0x11
	if accept {
		out[15] = 0x65
		be.PutUint16(out[16:], 46)
	} else {
		out[15] = 7
		out = tag(out, 0x102, []byte("J46"))
	}
	out = tag(out, 0x101, nil)
	if uniq != nil {
		out = tag(out, 0x103, uniq)
	}
	be.PutUint16(out[18:], uint16(len(out)-20))
	return out, accept
}
