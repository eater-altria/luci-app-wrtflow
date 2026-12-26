//go:build ignore

// Fixed-size JSON control for the disposable guest only. Never opens a TCP port.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"
)

func main() {
	dir, err := os.Getwd()
	if err != nil || dir != "/tmp/wf-transport" {
		panic("expected private guest directory")
	}
	l, err := net.Listen("unix", "size.sock")
	if err != nil {
		panic(err)
	}
	defer l.Close()
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		reply(c)
	}
}

func reply(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	var q struct {
		Method string
		Args   struct {
			Size    int
			Unicode bool
		}
	}
	line, err := bufio.NewReader(io.LimitReader(c, 1024)).ReadBytes('\n')
	if err != nil || json.Unmarshal(line, &q) != nil || q.Method != "fixture.size" {
		return
	}
	const prefix = `{"version":1,"data":"`
	const suffix = `"}`
	n := q.Args.Size
	if n < 64 || n > 2<<20 {
		return
	}
	fmt.Println(n)
	unit := "x"
	if q.Args.Unicode {
		unit = "流量🌐"
	}
	width := n - len(prefix) - len(suffix)
	io.WriteString(c, prefix+strings.Repeat(unit, width/len(unit))+strings.Repeat("x", width%len(unit))+suffix+"\n")
}
