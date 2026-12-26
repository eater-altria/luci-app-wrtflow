package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"sync"
	"syscall"
	"time"
)

const runDir = "/var/run/wrtflow"
const socketPath = runDir + "/data.sock"

func logErr(what string, err error) {
	if err != nil {
		log.Printf("%s: %v", what, err)
	}
}

type Server struct {
	sync.RWMutex
	h      *History
	status Status
}

func (s *Server) reply(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(4 * time.Second))
	var q Query
	if err := json.NewDecoder(io.LimitReader(c, 512)).Decode(&q); err != nil {
		return
	}
	s.RLock()
	result, err := s.h.query(q, s.status, time.Now().Unix())
	s.RUnlock()
	encoder := json.NewEncoder(c)
	if err != nil {
		encoder.Encode(map[string]string{"error": err.Error()})
		return
	}
	encoder.Encode(result)
}

func (s *Server) accept(l net.Listener) {
	slots := make(chan struct{}, 4)
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			go func() { defer func() { <-slots }(); s.reply(c) }()
		default:
			c.Close()
		}
	}
}

func (s *Server) save(store *Store, now int64, compact bool) {
	s.RLock()
	err := store.save(s.h, now, compact)
	s.RUnlock()
	s.Lock()
	store.status(&s.status, err)
	s.Unlock()
	logErr("save", err)
}

func serve(args []string) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	lan := flags.String("lan", "lan", "logical LAN")
	wan := flags.String("wan", "wan", "logical WAN")
	dir := flags.String("history", "/usr/lib/wrtflow", "private history directory")
	days := flags.Int("days", 90, "retention days")
	limit := flags.Int("limit", 16, "disk limit MiB")
	var relays relayConfig
	flags.Func("relay", "router relay backend: protocol,IP,port (repeatable)", relays.add)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if !validStorage(*dir) || !validNetwork.MatchString(*lan) || !validNetwork.MatchString(*wan) || *days < 1 || *days > 90 || *limit < 1 || *limit > 128 {
		return errors.New("invalid wrtflow configuration")
	}
	debug.SetMemoryLimit(56 * MiB)
	syscall.Umask(0077)
	if err := os.MkdirAll(runDir, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(runDir, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_NB|syscall.LOCK_EX); err != nil {
		return errors.New("wrtflow is already running")
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, os.Interrupt)
	defer signal.Stop(stop)
	router, _ := os.Hostname()
	s := &Server{h: newHistory(*days), status: Status{Router: cleanName(router), Days: *days, DeviceError: "starting"}}
	store := &Store{dir: *dir, limit: int64(*limit) * MiB}
	now := time.Now().Unix()
	err = store.load(s.h, now)
	logErr("load", err)
	store.status(&s.status, err)
	if err = os.Remove(socketPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return err
	}
	defer listener.Close()
	go s.accept(listener)
	collector := &Sampler{lanName: *lan, wanName: *wan, relays: relays}
	defer collector.meter.clear()
	lastFlush := now / quarter
	lastDay := now/day - 1
	lastError := ""
	for {
		t := time.Now().Unix() / sampleSeconds * sampleSeconds
		o, err := collector.observe(t)
		if err != nil {
			logErr("sample", err)
		} else {
			s.Lock()
			s.h.record(o)
			s.status.LAN = o.LAN
			s.status.WAN = o.WAN
			s.status.Offload = o.Offload
			s.status.DeviceError = o.DeviceError
			s.status.Relays = o.Relays
			s.status.IgnoredRelays = o.IgnoredRelays
			s.Unlock()
			if o.DeviceError != lastError && o.DeviceError != "" && o.DeviceError != "starting" {
				log.Printf("client meter: %s", o.DeviceError)
			}
			lastError = o.DeviceError
		}
		if t/quarter != lastFlush {
			s.save(store, t, t/day != lastDay)
			lastFlush = t / quarter
			lastDay = t / day
		}
		delay := time.Until(time.Unix(t+sampleSeconds, 0))
		if delay < 0 || delay > time.Duration(sampleSeconds)*time.Second {
			delay = time.Second
		}
		select {
		case <-stop:
			s.save(store, time.Now().Unix(), false)
			return nil
		case <-time.After(delay):
		}
	}
}

func request(args []string) error {
	if len(args) != 3 {
		return errors.New("expected from to target")
	}
	from, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil {
		return err
	}
	to, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil {
		return err
	}
	c, err := net.DialTimeout("unix", socketPath, time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if err = json.NewEncoder(c).Encode(Query{From: from, To: to, Target: args[2]}); err != nil {
		return err
	}
	buf, err := io.ReadAll(io.LimitReader(c, 2*MiB))
	if err != nil {
		return err
	}
	if !json.Valid(buf) {
		return errors.New("no data")
	}
	_, err = os.Stdout.Write(buf)
	return err
}

func main() {
	log.SetFlags(0)
	if len(os.Args) >= 2 {
		switch os.Args[1] {
		case "serve":
			if err := serve(os.Args[2:]); err != nil {
				log.Fatal(err)
			}
			return
		case "query":
			if err := request(os.Args[2:]); err != nil {
				fmt.Println(`{"error":"unavailable"}`)
				os.Exit(1)
			}
			return
		}
	}
	fmt.Fprintln(os.Stderr, "usage: wrtflow serve [options] | wrtflow query FROM TO TARGET")
	os.Exit(2)
}
