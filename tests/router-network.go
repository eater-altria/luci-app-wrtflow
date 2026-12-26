// UDP and TCP regression peer. Bind to a single fixture address on each link.
package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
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
	if os.Args[1] == "listen" || os.Args[1] == "tcp" {
		tcp()
		return
	}
	addr, err := net.ResolveUDPAddr("udp", os.Args[2])
	check(err)
	req, reply := bytes.Repeat([]byte("Q"), 128), bytes.Repeat([]byte("R"), 512)
	buf := make([]byte, 1024)
	if os.Args[1] == "serve" {
		conn, err := net.ListenUDP("udp", addr)
		check(err)
		for {
			n, src, err := conn.ReadFromUDP(buf)
			check(err)
			if bytes.Equal(buf[:n], req) {
				_, err = conn.WriteToUDP(reply, src)
				check(err)
			}
		}
	}
	conn, err := net.DialUDP("udp", nil, addr)
	check(err)
	count := 5
	if os.Args[1] == "burst" {
		count = 64
	}
	for i := 0; i < count; i++ {
		check(conn.SetDeadline(time.Now().Add(3 * time.Second)))
		_, err = conn.Write(req)
		check(err)
		n, err := conn.Read(buf)
		if os.Args[1] == "blocked" {
			if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
				fmt.Println("blocked by timeout")
				return
			}
			panic("expected UDP timeout")
		}
		check(err)
		if !bytes.Equal(buf[:n], reply) {
			panic("wrong response")
		}
	}
	fmt.Println(count, "replies", conn.LocalAddr(), addr)
}

func tcp() {
	req, reply := bytes.Repeat([]byte("Q"), 128), bytes.Repeat([]byte("R"), 8192)
	if os.Args[1] == "listen" {
		ln, err := net.Listen("tcp4", os.Args[2])
		check(err)
		for {
			c, err := ln.Accept()
			check(err)
			check(c.SetDeadline(time.Now().Add(5 * time.Second)))
			buf := make([]byte, len(req))
			_, err = io.ReadFull(c, buf)
			check(err)
			if bytes.Equal(buf, req) {
				_, err = c.Write(reply)
				check(err)
			}
			check(c.Close())
		}
	}
	c, err := net.DialTimeout("tcp4", os.Args[2], 4*time.Second)
	check(err)
	defer c.Close()
	check(c.SetDeadline(time.Now().Add(5 * time.Second)))
	_, err = c.Write(req)
	check(err)
	got, err := io.ReadAll(io.LimitReader(c, int64(len(reply)+1)))
	check(err)
	if !bytes.Equal(got, reply) {
		panic("wrong TCP response")
	}
	fmt.Println("TCP reply", len(got))
}
