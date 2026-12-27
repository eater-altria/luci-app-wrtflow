package main

// These are auxiliary columns. They never replace the WAN or client series.
// A missing column must remain distinct from a measured zero after rollups.
const (
	referenceKey = "recon:wan"
	clientIPKey  = "recon:clients"
	localLegKey  = "recon:local"
)

type signedTraffic struct {
	Down int64 `json:"down"`
	Up   int64 `json:"up"`
}

type trafficReconciliation struct {
	Seconds       int64           `json:"seconds"`
	RawWAN        Bytes           `json:"rawWAN"`
	RawDevices    Bytes           `json:"rawDevices"`
	Router        Bytes           `json:"router"`
	Reference     Bytes           `json:"reference"`
	Clients       Bytes           `json:"clients"`
	Local         Bytes           `json:"local"`
	RawDifference signedTraffic   `json:"rawDifference"`
	Difference    signedTraffic   `json:"difference"`
	History       []trafficBucket `json:"history"`
}

type reconciliationFrame struct {
	reference, clients, local             Bytes
	haveReference, haveClients, haveLocal bool
}

func (c *trafficReconciliation) observe(bins []trafficBucket, index int, seconds int64, wan, devices, router, reference, clients, local Bytes) {
	if c.History == nil {
		c.History = make([]trafficBucket, len(bins))
		for i, b := range bins {
			c.History[i].From, c.History[i].To = b.From, b.To
		}
	}
	c.Seconds += seconds
	c.RawWAN.add(wan)
	c.RawDevices.add(devices)
	c.Router.add(router)
	c.Reference.add(reference)
	c.Clients.add(clients)
	c.Local.add(local)
	c.RawDifference.Down += int64(wan.Down) - int64(devices.Down) - int64(router.Down)
	c.RawDifference.Up += int64(wan.Up) - int64(devices.Up) - int64(router.Up)
	// The two hooks need not be read simultaneously. Keep even a negative
	// net client leg; clipping it would silently bias longer windows.
	down := int64(reference.Down) - int64(clients.Down) + int64(local.Down) - int64(router.Down)
	up := int64(reference.Up) - int64(clients.Up) + int64(local.Up) - int64(router.Up)
	c.Difference.Down += down
	c.Difference.Up += up
	b := &c.History[index]
	b.Down += down
	b.Up += up
	b.Seconds += seconds
}
