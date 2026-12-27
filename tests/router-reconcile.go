//go:build ignore

// Isolated IPv4 UDP clients and relay. No production proxy or upstream access.
package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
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
	if len(token) != 24 || !bytes.Contains(cmd, append([]byte("j04="), token...)) || len(os.Args) != 3 {
		panic("isolated fixture only")
	}
	if os.Args[2] != "192.0.2.2:9000" && os.Args[2] != "192.0.2.2:9001" {
		panic("isolated endpoint only")
	}
	addr, err := net.ResolveUDPAddr("udp", os.Args[2])
	check(err)
	req, reply := bytes.Repeat([]byte("Q"), 128), bytes.Repeat([]byte("R"), 512)
	buf := make([]byte, 1024)
	conn, err := net.DialUDP("udp", nil, addr)
	check(err)
	if os.Args[1] == "transparent" || os.Args[1] == "redirect" {
		if addr.String() != "192.0.2.2:9000" {
			panic("fixture only")
		}
		bind := "10.11.0.1:19000"
		var lc net.ListenConfig
		if os.Args[1] == "transparent" {
			bind = addr.String()
			lc.Control = func(_, _ string, raw syscall.RawConn) error {
				return raw.Control(func(fd uintptr) { check(syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_TRANSPARENT, 1)) })
			}
		}
		listener, err := lc.ListenPacket(context.Background(), "udp4", bind)
		check(err)
		local := listener.(*net.UDPConn)
		for {
			n, src, err := local.ReadFromUDP(buf)
			check(err)
			if !src.IP.Equal(net.IPv4(10, 11, 0, 2)) || !bytes.Equal(buf[:n], req) {
				continue
			}
			check(conn.SetDeadline(time.Now().Add(3 * time.Second)))
			_, err = conn.Write(buf[:n])
			check(err)
			n, err = conn.Read(buf)
			check(err)
			if !bytes.Equal(buf[:n], reply) {
				panic("reply")
			}
			_, err = local.WriteToUDP(buf[:n], src)
			check(err)
		}
	}
	count := 1
	if os.Args[1] == "burst" {
		count = 64
	} else if os.Args[1] != "one" {
		panic("invalid mode")
	}
	for i := 0; i < count; i++ {
		time.Sleep(time.Millisecond)
		check(conn.SetDeadline(time.Now().Add(3 * time.Second)))
		_, err = conn.Write(req)
		check(err)
		n, err := conn.Read(buf)
		check(err)
		if !bytes.Equal(buf[:n], reply) {
			panic("wrong response")
		}
	}
	fmt.Println(count, "replies", conn.LocalAddr(), addr)
}
