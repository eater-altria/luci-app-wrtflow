//go:build ignore

// One fixed J54 probe on J46's isolated router. Linux ARM64 only.
package main

import (
	"bytes"
	"encoding/hex"
	"net"
	"os"
	"runtime"
	"strings"
	"syscall"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func main() {
	token, err := os.ReadFile("/tmp/token")
	check(err)
	cmd, err := os.ReadFile("/proc/cmdline")
	check(err)
	if len(os.Args) != 1 || runtime.GOARCH != "arm64" || len(token) != 24 ||
		!strings.Contains(" "+strings.TrimSpace(string(cmd))+" ", " j04="+string(token)+" ") {
		panic("J46 guest only")
	}
	dev, err := net.InterfaceByName("eth1")
	check(err)
	if dev.HardwareAddr.String() != "02:04:00:00:02:01" {
		panic("wrong carrier")
	}
	interfaces, err := net.Interfaces()
	check(err)
	for _, d := range interfaces {
		if d.Flags&net.FlagUp != 0 && d.Name != "lo" && d.Name != "eth0" && d.Name != "eth1" && d.Name != "pppoe-wan" {
			panic("unexpected active interface")
		}
	}
	sessions, err := os.ReadFile("/proc/net/pppoe")
	check(err)
	lines := strings.Split(strings.TrimSpace(string(sessions)), "\n")
	if len(lines) != 2 || strings.ToLower(strings.Join(strings.Fields(lines[1]), " ")) != "00002e00 02:04:00:00:02:02 eth1" {
		panic("wrong AC or session")
	}
	// IPv4 40 B, UDP 20 B to the existing silent-on-short-input AC peer.
	// IPv4 UDP checksum omitted. Six trailing zeroes count in PPPoE only.
	frame, err := hex.DecodeString("02040000020202040000020188641100002e00300021" +
		"45000028003640004011b68bc0000201c0000202" +
		"c054232800140000" + "000000000000000000000000" + "000000000000")
	check(err)
	if len(frame) != 68 || !bytes.Equal(frame[6:12], dev.HardwareAddr) {
		panic("invalid fixture")
	}
	once, err := os.OpenFile("/tmp/j54.once", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	check(err)
	check(once.Close())
	const proto = 0x6488 // htons(ETH_P_PPP_SES)
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, proto)
	check(err)
	defer syscall.Close(fd)
	addr := syscall.SockaddrLinklayer{Protocol: proto, Ifindex: dev.Index, Halen: 6}
	copy(addr.Addr[:], frame[:6])
	check(syscall.Sendto(fd, frame, 0, &addr))
}
