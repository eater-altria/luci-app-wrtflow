package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestRDiagnosticCleanup(t *testing.T) {
	for _, mode := range []string{"normalShutdown", "normalScopeLoss", "readFailedShutdown", "readFailedScopeLoss", "replacementFailedRead", "foreign", "restartInactive"} {
		t.Run(mode, func(t *testing.T) {
			var m Meter
			m.ip.rules = "dummy\n"
			m.ip.localRules = "counter lcdown { packets 0 bytes 0 }\ncounter lcup { packets 0 bytes 0 }\n"
			m.ip.epoch = "one"
			m.carrier.run = func(input, bin string, args ...string) ([]byte, error) { return nil, errors.New("unsupported") }
			installed := mode == "restartInactive" || mode == "foreign"
			handle, reads, deletes, creates := 6, 0, 0, 0
			failRead := false
			m.localLeg.run = func(input, bin string, args ...string) ([]byte, error) {
				if input != "" {
					if !strings.Contains(input, "create table inet wrtflow_ip") || mode == "foreign" {
						t.Fatal(input)
					}
					installed = true
					handle++
					creates++
					failRead = strings.HasPrefix(mode, "readFailed") || mode == "replacementFailedRead" && creates == 2
					return nil, nil
				}
				if args[0] == "delete" {
					if !installed || mode == "foreign" || strings.Join(args, " ") != fmt.Sprintf("delete table inet handle %d", handle) {
						t.Fatal(args)
					}
					installed = false
					deletes++
					return nil, nil
				}
				if strings.Join(args, " ") != "-j list table inet wrtflow_ip" {
					t.Fatal(args)
				}
				reads++
				if !installed {
					return nil, errors.New("absent")
				}
				if failRead {
					failRead = false
					return nil, context.DeadlineExceeded
				}
				owner := "wrtflow-v1"
				if mode == "foreign" {
					owner = "foreign"
				}
				return []byte(fmt.Sprintf(`{"nftables":[{"table":{"family":"inet","name":"wrtflow_ip","comment":"%s","handle":%d}},{"counter":{"name":"lcdown","bytes":0,"packets":0}},{"counter":{"name":"lcup","bytes":0,"packets":0}}]}`, owner, handle)), nil
			}
			observe := func() { m.observeReconciliation(context.Background(), &Observation{}) }
			if mode != "restartInactive" {
				observe()
			}
			if mode == "replacementFailedRead" {
				m.ip.epoch = "two"
				observe()
			}
			prior := m.localLeg.handle
			if strings.HasSuffix(mode, "ScopeLoss") || mode == "restartInactive" {
				m.ip.rules = ""
				m.ip.localRules = ""
				observe()
			}
			m.clear()
			t.Logf("creates=%d reads=%d deletes=%d remembered=%d current=%d tablePresent=%t", creates, reads, deletes, prior, handle, installed)
			if installed != (mode == "foreign") {
				t.Error("unexpected residual table")
			}
		})
	}
}

func TestReconciliationStartupRecovery(t *testing.T) {
	for _, family := range []string{"inet", "netdev"} {
		for _, mode := range []string{"timeout", "commandFailed", "foreignAfterTimeout", "replacedAfterAdoption", "foreignAfterAdoption", "deleteRetry"} {
			t.Run(family+"_"+mode, func(t *testing.T) {
				var m Meter
				own, other := &m.localLeg, &m.carrier
				if family == "netdev" {
					own, other = other, own
				}
				other.run = func(input, bin string, args ...string) ([]byte, error) { return nil, errors.New("command_failed") }
				reads, deletes := 0, 0
				own.run = func(input, bin string, args ...string) ([]byte, error) {
					if input != "" {
						t.Fatal(input)
					}
					if args[0] == "delete" {
						if strings.Join(args, " ") != "delete table "+family+" handle 7" {
							t.Fatal(args)
						}
						deletes++
						if mode == "deleteRetry" && deletes == 1 {
							return nil, errors.New("command_failed")
						}
						return nil, nil
					}
					if strings.Join(args, " ") != "-j list table "+family+" wrtflow_ip" {
						t.Fatal(args)
					}
					reads++
					if reads == 1 {
						switch mode {
						case "timeout", "foreignAfterTimeout":
							return nil, context.DeadlineExceeded
						case "commandFailed":
							return nil, errors.New("command_failed")
						}
					}
					tag, h := "wrtflow-v1", 7
					if reads >= 2 && strings.HasPrefix(mode, "foreign") {
						tag = "foreign"
					}
					if reads >= 2 && mode == "replacedAfterAdoption" {
						h = 8
					}
					return []byte(fmt.Sprintf(`{"nftables":[{"table":{"family":"%s","name":"wrtflow_ip","comment":"%s","handle":%d}}]}`, family, tag, h)), nil
				}
				for i := 0; i < 3; i++ {
					m.observeReconciliation(context.Background(), &Observation{})
				}
				m.clear()
				want := 1
				if strings.HasPrefix(mode, "foreign") || mode == "replacedAfterAdoption" {
					want = 0
				}
				if mode == "deleteRetry" {
					want = 2
				}
				t.Logf("reads=%d deleteAttempts=%d pending=%t", reads, deletes, own.dirty())
				if deletes != want || own.dirty() {
					t.Errorf("expected %d delete attempts", want)
				}
			})
		}
	}
}
