package main

import (
	"bytes"
	"encoding/json"
)

// The store binds the extension to the exact base JSON before joining.
// One-based positions distinguish successive observations of the same IP
// without storing another copy of the address or profile.
type deviceStateExtra struct {
	Online    int64                `json:"o,omitempty"`
	Addresses []deviceAddressExtra `json:"a,omitempty"`
}
type deviceAddressExtra struct {
	Index   uint8   `json:"i"`
	Since   int64   `json:"s,omitempty"`
	Samples []int64 `json:"p,omitempty"`
	Shared  bool    `json:"h,omitempty"`
	Changes []int64 `json:"c,omitempty"`
}

func hasAddressExtra(a deviceAddress) bool {
	return a.Since != 0 || len(a.Samples) != 0 || a.Shared || len(a.SharedChanges) != 0
}

// Snapshot data is immutable. Copy only records' address slices that
// contain extension fields. The remaining slices are shared read-only.
func splitDeviceState(in map[string]deviceRecord) (base map[string]deviceRecord, evidence any) {
	// Size two shared buffers once instead of allocating two slices per
	// device. Both input and output are immutable state-store snapshots.
	var nRecords, nAddresses, nExtra int
	for _, d := range in {
		before := nExtra
		for _, a := range d.Addresses {
			if hasAddressExtra(a) {
				nExtra++
			}
		}
		if nExtra != before {
			nAddresses += len(d.Addresses)
		}
		if nExtra != before || d.LastOnline != 0 {
			nRecords++
		}
	}
	if nRecords == 0 {
		return in, nil
	}
	base = make(map[string]deviceRecord, len(in))
	extra := make(map[string]deviceStateExtra, nRecords)
	addresses := make([]deviceAddress, nAddresses)
	entries := make([]deviceAddressExtra, 0, nExtra)
	for k, d := range in {
		start := len(entries)
		for i, a := range d.Addresses {
			if !hasAddressExtra(a) {
				continue
			}
			if len(entries) == start {
				n := len(d.Addresses)
				copy(addresses[:n], d.Addresses)
				d.Addresses, addresses = addresses[:n:n], addresses[n:]
			}
			entries = append(entries, deviceAddressExtra{
				Index: uint8(i + 1), Since: a.Since, Samples: a.Samples,
				Shared: a.Shared, Changes: a.SharedChanges,
			})
			d.Addresses[i] = deviceAddress{Key: a.Key, IP: a.IP, At: a.At}
		}
		if len(entries) != start || d.LastOnline != 0 {
			extra[k] = deviceStateExtra{Online: d.LastOnline, Addresses: entries[start:len(entries):len(entries)]}
			d.LastOnline = 0
		}
		base[k] = d
	}
	return base, extra
}

func (x deviceAddressExtra) valid(first, at int64) bool {
	if x.Since == 0 && len(x.Samples) == 0 && !x.Shared && len(x.Changes) == 0 {
		return false
	}
	if len(x.Samples) > 4 || len(x.Changes) > deviceSharedLimit || x.Since != 0 && (x.Since < first || x.Since >= at) {
		return false
	}
	prev := x.Since
	for _, ts := range x.Samples {
		if prev <= 0 || ts <= prev || ts >= at {
			return false
		}
		prev = ts
	}
	start := x.Since
	if start == 0 {
		start = at
	}
	for i, ts := range x.Changes {
		// A removal can happen after the last sighting of this address.
		if ts < start || ts > 253402300799 || i > 0 && ts <= x.Changes[i-1] {
			return false
		}
	}
	return true
}

// On extension failure return the untouched r1 payload, never a partially
// patched map. The module still validates the complete record on restore.
func joinDeviceState(base, evidence json.RawMessage) (json.RawMessage, error) {
	if len(base) == 0 || len(base) > maxModuleState || len(evidence) > maxModuleState {
		return base, errInvalid
	}
	if len(evidence) == 0 {
		return base, nil
	}
	// Evidence contains only device keys, short field names, integers and
	// flags. Reject oversized object arrays before decoding their elements.
	if bytes.Count(evidence, []byte("{")) > 1+deviceCapacity*(1+8) || bytes.Contains(evidence, []byte("null")) {
		return base, errInvalid
	}
	var extra map[string]deviceStateExtra
	if decodeArgs(evidence, &extra) != nil || len(extra) > deviceCapacity {
		return base, errInvalid
	}
	if len(extra) == 0 {
		return base, nil
	}
	var records map[string]*deviceRecord
	if decodeArgs(base, &records) != nil || len(records) > deviceCapacity {
		return base, errInvalid
	}
	for k, d := range records {
		if d == nil || len(d.Addresses) > 8 || d.LastOnline != 0 {
			return base, errInvalid
		}
		for _, a := range d.Addresses {
			if hasAddressExtra(a) || a.Key != k {
				return base, errInvalid
			}
		}
	}
	for k, x := range extra {
		d := records[k]
		if d == nil || !deviceKey(k) || len(x.Addresses) > len(d.Addresses) || x.Online == 0 && len(x.Addresses) == 0 {
			return base, errInvalid
		}
		if x.Online != 0 && (x.Online < d.First || x.Online > d.Last) {
			return base, errInvalid
		}
		d.LastOnline = x.Online
		var prev uint8
		for _, v := range x.Addresses {
			if v.Index <= prev || int(v.Index) > len(d.Addresses) {
				return base, errInvalid
			}
			prev = v.Index
			a := &d.Addresses[v.Index-1]
			if !v.valid(d.First, a.At) {
				return base, errInvalid
			}
			a.Since, a.Samples, a.Shared, a.SharedChanges = v.Since, v.Samples, v.Shared, v.Changes
		}
	}
	joined, err := json.Marshal(records)
	if err != nil || len(joined) > maxModuleState {
		return base, errInvalid
	}
	return joined, nil
}
