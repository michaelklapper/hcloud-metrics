package cli

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/michaelklapper/hcloud-metrics/internal/analyze"
	"github.com/michaelklapper/hcloud-metrics/internal/hetzner"
	"github.com/michaelklapper/hcloud-metrics/internal/selector"
)

// liveStep is the finest metrics resolution asked for in status and watch.
const liveStep = 10 * time.Second

// liveStepFor returns liveStep, or a coarser whole-second step for long
// windows, so a window always fits in one metrics request per server.
func liveStepFor(window time.Duration) time.Duration {
	n := time.Duration(hetzner.MaxSamples - 1)
	step := ((window+n-1)/n + time.Second - 1).Truncate(time.Second)
	return max(step, liveStep)
}

// statsJSON is analyze.Stats with JSON names.
type statsJSON struct {
	Avg float64 `json:"avg"`
	P95 float64 `json:"p95"`
	Max float64 `json:"max"`
	N   int     `json:"samples"`
}

func toJSON(s analyze.Stats) statsJSON {
	return statsJSON{Avg: s.Avg, P95: s.P95, Max: s.Max, N: s.Count}
}

type serverStatus struct {
	ID              int64             `json:"id"`
	Name            string            `json:"name"`
	Status          string            `json:"status"`
	Labels          map[string]string `json:"labels"`
	Cores           int               `json:"cores"`
	FloatingIPs     []string          `json:"floating_ips"` // floating IPs pointing here: the server receiving the traffic
	MetricsMissing  bool              `json:"metrics_missing,omitempty"`
	CPU             statsJSON         `json:"cpu"`         // percent of all vCPUs, 0–100
	CPUHetzner      statsJSON         `json:"cpu_hetzner"` // as the Hetzner console shows it, 0–100×cores
	DiskReadBps     statsJSON         `json:"disk_read_bytes_per_s"`
	DiskWriteBps    statsJSON         `json:"disk_write_bytes_per_s"`
	DiskReadIOPS    statsJSON         `json:"disk_read_iops"`
	DiskWriteIOPS   statsJSON         `json:"disk_write_iops"`
	NetInBps        statsJSON         `json:"net_in_bytes_per_s"`
	NetOutBps       statsJSON         `json:"net_out_bytes_per_s"`
	TrafficOut      int64             `json:"traffic_outgoing_bytes"`
	TrafficIn       int64             `json:"traffic_ingoing_bytes"`
	TrafficIncluded int64             `json:"traffic_included_bytes"`
}

type volumeStatus struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	SizeGB   int    `json:"size_gb"`
	ServerID *int64 `json:"server_id"`
	Server   string `json:"server"`
}

type fipStatus struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	IP       string `json:"ip"`
	ServerID *int64 `json:"server_id"`
	Server   string `json:"server"`
}

type boxStatus struct {
	Name          string  `json:"name"`
	UsedBytes     int64   `json:"used_bytes"`
	CapacityBytes int64   `json:"capacity_bytes"`
	UsedPct       float64 `json:"used_pct"`
}

type projectStatus struct {
	Name         string            `json:"name"`
	Servers      []serverStatus    `json:"servers"`
	Volumes      []volumeStatus    `json:"volumes"`
	FloatingIPs  []fipStatus       `json:"floating_ips"`
	StorageBoxes []boxStatus       `json:"storage_boxes"`
	Flags        []analyze.Flag    `json:"flags"`
	Warnings     []string          `json:"warnings,omitempty"`
	Rate         hetzner.RateLimit `json:"-"`
	AllServers   []hetzner.Server  `json:"-"` // also those the selector hides, for watch events
}

// collectLive reads the project's current state, with metrics over the last
// window for the servers sel matches.
func collectLive(ctx context.Context, c *hetzner.Client, project string, now time.Time, window time.Duration, sel selector.Selector) (projectStatus, error) {
	ps := projectStatus{Name: project, Servers: []serverStatus{}, Volumes: []volumeStatus{}, FloatingIPs: []fipStatus{}, StorageBoxes: []boxStatus{}, Flags: []analyze.Flag{}}
	servers, err := c.Servers(ctx)
	if err != nil {
		return ps, err
	}
	slices.SortFunc(servers, func(a, b hetzner.Server) int { return strings.Compare(a.Name, b.Name) })
	ps.AllServers = servers
	names := map[int64]string{}
	for _, s := range servers {
		names[s.ID] = s.Name
	}
	for _, s := range servers {
		if !sel.Matches(s.Labels) {
			continue
		}
		ss := serverStatus{ID: s.ID, Name: s.Name, Status: s.Status, Labels: s.Labels, Cores: s.Cores, FloatingIPs: []string{},
			TrafficOut: s.OutgoingTraffic, TrafficIn: s.IngoingTraffic, TrafficIncluded: s.IncludedTraffic}
		series, err := c.Metrics(ctx, s.ID, now.Add(-window), now, liveStepFor(window))
		switch {
		case hetzner.IsNotFound(err):
			ss.MetricsMissing = true
			ps.Warnings = append(ps.Warnings, fmt.Sprintf("server %s (%d) disappeared while reading metrics", s.Name, s.ID))
		case hetzner.IsUnauthorized(err) || hetzner.IsRateLimited(err) || ctx.Err() != nil:
			return ps, err // affects the whole project
		case err != nil:
			// e.g. a server created seconds ago during a rotation: show the
			// rest of the project instead of failing the whole refresh
			ss.MetricsMissing = true
			ps.Warnings = append(ps.Warnings, fmt.Sprintf("metrics for server %s (%d) unavailable: %v", s.Name, s.ID, err))
		default:
			cpu := analyze.Compute(analyze.NormalizeCPU(series["cpu"], s.Cores))
			ss.CPU = toJSON(cpu)
			ss.CPUHetzner = toJSON(analyze.Compute(series["cpu"]))
			ss.DiskReadBps = toJSON(analyze.Compute(series["disk.0.bandwidth.read"]))
			ss.DiskWriteBps = toJSON(analyze.Compute(series["disk.0.bandwidth.write"]))
			ss.DiskReadIOPS = toJSON(analyze.Compute(series["disk.0.iops.read"]))
			ss.DiskWriteIOPS = toJSON(analyze.Compute(series["disk.0.iops.write"]))
			ss.NetInBps = toJSON(analyze.Compute(series["network.0.bandwidth.in"]))
			ss.NetOutBps = toJSON(analyze.Compute(series["network.0.bandwidth.out"]))
			if f := analyze.CPUFlag(s.Name, cpu); f != nil {
				ps.Flags = append(ps.Flags, *f)
			}
		}
		if f := analyze.TrafficFlag(s.Name, float64(s.OutgoingTraffic), float64(s.IncludedTraffic)); f != nil {
			ps.Flags = append(ps.Flags, *f)
		}
		ps.Servers = append(ps.Servers, ss)
	}
	serverName := func(id *int64) string {
		if id == nil {
			return "detached"
		}
		if n, ok := names[*id]; ok {
			return n
		}
		return "#" + strconv.FormatInt(*id, 10)
	}

	vols, err := c.Volumes(ctx)
	if err != nil {
		return ps, err
	}
	for _, v := range vols {
		ps.Volumes = append(ps.Volumes, volumeStatus{ID: v.ID, Name: v.Name, SizeGB: v.SizeGB, ServerID: v.ServerID, Server: serverName(v.ServerID)})
	}
	fips, err := c.FloatingIPs(ctx)
	if err != nil {
		return ps, err
	}
	for _, f := range fips {
		ps.FloatingIPs = append(ps.FloatingIPs, fipStatus{ID: f.ID, Name: f.Name, IP: f.IP, ServerID: f.ServerID, Server: serverName(f.ServerID)})
		for i := range ps.Servers {
			if f.ServerID != nil && *f.ServerID == ps.Servers[i].ID {
				ps.Servers[i].FloatingIPs = append(ps.Servers[i].FloatingIPs, f.IP)
			}
		}
	}
	boxes, err := c.StorageBoxes(ctx)
	switch {
	case hetzner.IsForbidden(err) || hetzner.IsNotFound(err):
		ps.Warnings = append(ps.Warnings, "storage boxes not readable with this token")
	case err != nil:
		return ps, err
	}
	for _, b := range boxes {
		bs := boxStatus{Name: b.Name, UsedBytes: b.UsedBytes, CapacityBytes: b.CapacityBytes}
		if b.CapacityBytes > 0 {
			bs.UsedPct = float64(b.UsedBytes) / float64(b.CapacityBytes) * 100
		}
		ps.StorageBoxes = append(ps.StorageBoxes, bs)
		if f := analyze.StorageFlag(b.Name, float64(b.UsedBytes), float64(b.CapacityBytes)); f != nil {
			ps.Flags = append(ps.Flags, *f)
		}
	}
	ps.Rate = c.Rate
	return ps, nil
}

// serverTable is the per-server table shared by status and watch.
func serverTable(projects []projectStatus) Table {
	t := Table{Columns: []string{"project", "server", "status", "active", "vcpus", "cpu_avg", "cpu_max", "disk_r", "disk_w", "iops_r/w", "net_in", "net_out", "traffic"}}
	for _, p := range projects {
		for _, s := range p.Servers {
			active := "-"
			if len(s.FloatingIPs) > 0 {
				active = strings.Join(s.FloatingIPs, ",")
			}
			row := []string{p.Name, s.Name, s.Status, active, strconv.Itoa(s.Cores)}
			if s.MetricsMissing {
				row = append(row, "-", "-", "-", "-", "-", "-", "-")
			} else {
				row = append(row, stat(s.CPU, s.CPU.Avg, pct), stat(s.CPU, s.CPU.Max, pct),
					stat(s.DiskReadBps, s.DiskReadBps.Avg, humanRate), stat(s.DiskWriteBps, s.DiskWriteBps.Avg, humanRate),
					stat(s.DiskReadIOPS, s.DiskReadIOPS.Avg, num)+"/"+stat(s.DiskWriteIOPS, s.DiskWriteIOPS.Avg, num),
					stat(s.NetInBps, s.NetInBps.Avg, humanRate), stat(s.NetOutBps, s.NetOutBps.Avg, humanRate))
			}
			traffic := humanBytes(float64(s.TrafficOut)) + " / " + humanBytes(float64(s.TrafficIncluded))
			if s.TrafficIncluded > 0 {
				traffic += fmt.Sprintf(" (%.0f%%)", float64(s.TrafficOut)/float64(s.TrafficIncluded)*100)
			}
			t.Rows = append(t.Rows, append(row, traffic))
		}
	}
	return t
}

// cpuNote explains the CPU columns next to the server table.
const cpuNote = "cpu: share of all vCPUs (100% = every core busy). The Hetzner console adds the cores up instead: 90% here on 2 vCPUs is 180% there."

// stat formats v, or "-" when the window held no samples (which is not the
// same as an idle server).
func stat(s statsJSON, v float64, f func(float64) string) string {
	if s.N == 0 {
		return "-"
	}
	return f(v)
}

func sortedLabelKeys(l map[string]string) []string {
	keys := make([]string, 0, len(l))
	for k := range l {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
