package hetzner

import "time"

// Server is the part of a Hetzner server this tool needs.
type Server struct {
	ID                                               int64
	Name, Status                                     string
	Labels                                           map[string]string
	Cores                                            int
	Type                                             string // server type name, e.g. cx22
	IncludedTraffic, IngoingTraffic, OutgoingTraffic int64
	Created                                          time.Time
}

// Volume is a block storage volume; ServerID is nil when detached.
type Volume struct {
	ID       int64
	Name     string
	SizeGB   int
	ServerID *int64
	Labels   map[string]string
}

// FloatingIP is a floating IP; ServerID is nil when unassigned.
type FloatingIP struct {
	ID       int64
	Name, IP string
	ServerID *int64
	Labels   map[string]string
}

// StorageBox carries capacity and usage in bytes.
type StorageBox struct {
	ID                                                 int64
	Name, Status                                       string
	Labels                                             map[string]string
	CapacityBytes, UsedBytes, DataBytes, SnapshotBytes int64
}

// Sample is one metric value at a point in time.
type Sample struct {
	TS    time.Time
	Value float64
}

// Series maps Hetzner's time series names (cpu, disk.0.iops.read, ...) to samples.
type Series map[string][]Sample

type serverJSON struct {
	ID              int64             `json:"id"`
	Name            string            `json:"name"`
	Status          string            `json:"status"`
	Labels          map[string]string `json:"labels"`
	Created         time.Time         `json:"created"`
	IncludedTraffic int64             `json:"included_traffic"`
	IngoingTraffic  int64             `json:"ingoing_traffic"`
	OutgoingTraffic int64             `json:"outgoing_traffic"`
	ServerType      struct {
		Name  string `json:"name"`
		Cores int    `json:"cores"`
	} `json:"server_type"`
}

func (s serverJSON) toServer() Server {
	return Server{
		ID: s.ID, Name: s.Name, Status: s.Status, Labels: s.Labels, Cores: s.ServerType.Cores, Type: s.ServerType.Name,
		IncludedTraffic: s.IncludedTraffic, IngoingTraffic: s.IngoingTraffic, OutgoingTraffic: s.OutgoingTraffic,
		Created: s.Created,
	}
}

type volumeJSON struct {
	ID     int64             `json:"id"`
	Name   string            `json:"name"`
	Size   int               `json:"size"`
	Server *int64            `json:"server"`
	Labels map[string]string `json:"labels"`
}

type floatingIPJSON struct {
	ID     int64             `json:"id"`
	Name   string            `json:"name"`
	IP     string            `json:"ip"`
	Server *int64            `json:"server"`
	Labels map[string]string `json:"labels"`
}

type storageBoxJSON struct {
	ID             int64             `json:"id"`
	Name           string            `json:"name"`
	Status         string            `json:"status"`
	Labels         map[string]string `json:"labels"`
	StorageBoxType struct {
		Size int64 `json:"size"`
	} `json:"storage_box_type"`
	Stats struct {
		Size          int64 `json:"size"`
		SizeData      int64 `json:"size_data"`
		SizeSnapshots int64 `json:"size_snapshots"`
	} `json:"stats"`
}
