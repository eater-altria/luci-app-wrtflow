package main

import (
	"context"
	"maps"
)

type intMetricSnapshot struct {
	sample    Sample
	devices   []DeviceInfo
	devicesAt int64
	signals   map[string]map[string]float64
}

// Published samples and device slices are immutable. SetSignals replaces
// whole source maps, so only the outer index needs copying under the lock.
func (r *Runtime) metricSnapshot(ctx context.Context) (intMetricSnapshot, error) {
	if err := acquireUntil(ctx, r.mu.TryRLock); err != nil {
		return intMetricSnapshot{}, err
	}
	defer r.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return intMetricSnapshot{}, err
	}
	return intMetricSnapshot{
		sample: r.latest, devices: r.devices, devicesAt: r.devicesAt,
		signals: maps.Clone(r.signals),
	}, nil
}
