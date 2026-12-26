package main

import (
	"syscall"
	"testing"
)

func cpuF07() int64 {
	var r syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &r)
	return r.Utime.Nano() + r.Stime.Nano()
}
func BenchmarkF07Idle(b *testing.B) {
	s := Store{dir: b.TempDir(), limit: 16 * MiB}
	h := sampleHistory()
	for i := int64(0); i < hour; i += 5 {
		h.add(testFrame(t0 + i))
	}
	if e := s.save(h.checkpoint(), h.last(), false); e != nil {
		b.Fatal(e)
	}
	b.ResetTimer()
	cpu := cpuF07()
	for n := 0; n < b.N; n++ {
		if e := s.save(h.checkpoint(), h.last(), false); e != nil {
			b.Fatal(e)
		}
	}
	b.ReportMetric(float64(cpuF07()-cpu)/float64(b.N)/1e6, "cpu-ms/op")
}
func BenchmarkF07Active(b *testing.B) {
	s := Store{dir: b.TempDir(), limit: 16 * MiB}
	h := sampleHistory()
	b.ResetTimer()
	cpu := cpuF07()
	for n := 0; n < b.N; n++ {
		for i := int64(0); i < hour; i += 5 {
			h.add(testFrame(t0 + int64(n)*hour + i))
			if (i+5)%quarter == 0 {
				if e := s.save(h.checkpoint(), h.last(), false); e != nil {
					b.Fatal(e)
				}
			}
		}
	}
	b.ReportMetric(float64(cpuF07()-cpu)/float64(b.N)/1e6, "cpu-ms/op")
}
