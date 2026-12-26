package main

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestDiscovery(t *testing.T) {
	raw := func(s string) []byte {
		b, e := hex.DecodeString(s)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	padi := raw("ffffffffffff020400000201886311090000000c01010000010300040102aaff")
	padr := raw("020400000202020400000201886311190000000c01010000010300040102aaff")
	pado := raw("0204000002010204000002028863110700000013010200034a343601010000010300040102aaff")
	pads := raw("02040000020102040000020288631165002e000c01010000010300040102aaff")
	if b, ok := response(append(bytes.Clone(padi), make([]byte, 28)...), false); ok || !bytes.Equal(b, pado) {
		t.Fatal("offer or Host-Uniq mismatch", b)
	}
	if b, ok := response(padr, true); !ok || !bytes.Equal(b, pads) {
		t.Fatal("session or Host-Uniq mismatch", b)
	}
	reject := func(p []byte, offered bool) {
		t.Helper()
		if b, ok := response(p, offered); ok || b != nil {
			t.Fatal("unrelated frame accepted", p)
		}
	}
	reject(padr, false)
	for i := range padi {
		reject(padi[:i], false)
	}
	for _, i := range []int{0, 6, 12, 14, 15, 16, 18, 22, 26} {
		p := bytes.Clone(padi)
		p[i] ^= 1
		reject(p, true)
	}
}
