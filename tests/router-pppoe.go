//go:build ignore

// Single-session discovery for the J46 isolated upstream. The firmware's
// pppd plugin owns the session, LCP, IPCP and the kernel PPP data path.
package main

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"
	"time"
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
	if len(token) != 24 || !strings.Contains(" "+strings.TrimSpace(string(cmd))+" ", " j04="+string(token)+" ") {
		panic("guest only")
	}
	dev, err := net.InterfaceByName("eth0")
	check(err)
	if !bytes.Equal(dev.HardwareAddr, local) {
		panic("unexpected upstream")
	}
	all, err := net.Interfaces()
	check(err)
	for _, d := range all {
		if d.Index != dev.Index && d.Flags&net.FlagUp != 0 && d.Flags&net.FlagLoopback == 0 {
			panic("unexpected active interface")
		}
	}
	const disc = 0x6388 // htons(ETH_P_PPP_DISC) on ARM64 LE
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, disc)
	check(err)
	addr := syscall.SockaddrLinklayer{Protocol: disc, Ifindex: dev.Index, Halen: 6}
	copy(addr.Addr[:], client)
	check(syscall.Bind(fd, &syscall.SockaddrLinklayer{Protocol: disc, Ifindex: dev.Index}))
	check(syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &syscall.Timeval{Sec: 1}))
	buf := make([]byte, 1518)
	offered := false
	fmt.Println("J46 ready")
	for until := time.Now().Add(75 * time.Second); time.Now().Before(until); {
		n, _, e := syscall.Recvfrom(fd, buf, 0)
		if e == syscall.EAGAIN || e == syscall.EINTR {
			continue
		}
		check(e)
		packet, session := response(buf[:n], offered)
		if packet == nil {
			continue
		}
		check(syscall.Sendto(fd, packet, 0, &addr))
		offered = true
		if session {
			fmt.Println("J46 accepted session 46")
			const pppd = "/usr/sbin/pppd"
			check(syscall.Exec(pppd, []string{pppd, "nodetach", "logfd", "2", "noauth", "noipv6", "nodefaultroute", "noipdefault", "mtu", "1492", "mru", "1492", "192.0.2.2:192.0.2.1", "plugin", "pppoe.so", "nic-eth0", "pppoe-sess", "46:02:04:00:00:02:01"}, os.Environ()))
		}
	}
	panic("discovery timed out")
}
