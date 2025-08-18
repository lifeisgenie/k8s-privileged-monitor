package sampler

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"k8s-privileged-monitor/pkg/agg"
	"k8s-privileged-monitor/pkg/cgroup"
	"k8s-privileged-monitor/pkg/indexer"
	"k8s-privileged-monitor/pkg/types"
)

type Sampler struct {
	NodeName string
	IX       *indexer.Indexer
	Store    *agg.Store
	CGVer    cgroup.Version

	prevNodeCPU uint64
	prevNodeTS  time.Time

	prevPodCPU map[string]uint64   // key: Pod UID
	prevPodTS  map[string]time.Time // key: Pod UID
}

func New(node string, ix *indexer.Indexer, st *agg.Store) *Sampler {
	return &Sampler{
		NodeName:   node,
		IX:         ix,
		Store:      st,
		CGVer:      cgroup.Detect(),
		prevPodCPU: map[string]uint64{},
		prevPodTS:  map[string]time.Time{},
	}
}

func (s *Sampler) Tick() {
	now := time.Now().UTC()

	// ---- Node snapshot ----
	nm := types.Metrics{Timestamp: now, Node: s.NodeName}
	if s.CGVer == cgroup.V2 {
		cpu, _ := cgroup.ReadCPUUsageV2("/sys/fs/cgroup") // usec (누계)
		if !s.prevNodeTS.IsZero() && s.prevNodeCPU > 0 {
			du := cpu - s.prevNodeCPU              // usec
			dt := now.Sub(s.prevNodeTS).Seconds() // s
			if dt > 0 {
				nm.CPUMillicores = int64((float64(du)/1e6)/dt * 1000.0)
			}
		}
		s.prevNodeCPU = cpu
		s.prevNodeTS = now

		nm.MemoryBytes, _ = readNodeMemUsed()
		nm.DiskReadBytes, nm.DiskWriteBytes, _ = cgroup.ReadIOBytesV2("/sys/fs/cgroup")
		nm.NetworkRxBytes, nm.NetworkTxBytes, _ = readNodeNetBytes()
	} else {
		cpu, _ := cgroup.ReadCPUUsageV1("/sys/fs/cgroup/cpu,cpuacct") // ns (누계)
		if !s.prevNodeTS.IsZero() && s.prevNodeCPU > 0 {
			dn := cpu - s.prevNodeCPU
			dt := now.Sub(s.prevNodeTS).Seconds()
			if dt > 0 {
				nm.CPUMillicores = int64((float64(dn)/1e9)/dt * 1000.0)
			}
		}
		s.prevNodeCPU = cpu
		s.prevNodeTS = now

		nm.MemoryBytes, _ = readNodeMemUsed()
		nm.DiskReadBytes, nm.DiskWriteBytes, _ = cgroup.ReadIOBytesV1("/sys/fs/cgroup/blkio")
		nm.NetworkRxBytes, nm.NetworkTxBytes, _ = readNodeNetBytes()
	}
	s.Store.Add(types.Key{Kind: types.KindNode, Node: s.NodeName}, nm)

	// ---- Pods on this node ----
	pods := s.IX.ListPodsOnNode(s.NodeName)
	for _, p := range pods {
		pm := types.Metrics{
			Timestamp:  now,
			Node:       s.NodeName,
			Namespace:  p.Namespace,
			Deployment: p.Deployment,
			Pod:        p.Name,
		}

		cg := findPodCgroupPath(p.UID)
		if cg != "" {
			if s.CGVer == cgroup.V2 {
				cpu, _ := cgroup.ReadCPUUsageV2(cg) // usec 누계
				if prev := s.prevPodCPU[p.UID]; prev > 0 {
					dt := now.Sub(s.prevPodTS[p.UID]).Seconds()
					if dt > 0 {
						du := cpu - prev
						pm.CPUMillicores = int64((float64(du)/1e6)/dt * 1000.0)
					}
				}
				s.prevPodCPU[p.UID] = cpu
				s.prevPodTS[p.UID] = now

				pm.MemoryBytes, _ = cgroup.ReadMemCurrentV2(cg)
				pm.DiskReadBytes, pm.DiskWriteBytes, _ = cgroup.ReadIOBytesV2(cg)
			} else {
				cpu, _ := cgroup.ReadCPUUsageV1(filepath.Join("/sys/fs/cgroup/cpu,cpuacct", cg)) // ns 누계
				if prev := s.prevPodCPU[p.UID]; prev > 0 {
					dt := now.Sub(s.prevPodTS[p.UID]).Seconds()
					if dt > 0 {
						dn := cpu - prev
						pm.CPUMillicores = int64((float64(dn)/1e9)/dt * 1000.0)
					}
				}
				s.prevPodCPU[p.UID] = cpu
				s.prevPodTS[p.UID] = now

				pm.MemoryBytes, _ = cgroup.ReadMemCurrentV1(filepath.Join("/sys/fs/cgroup/memory", cg))
				pm.DiskReadBytes, pm.DiskWriteBytes, _ = cgroup.ReadIOBytesV1(filepath.Join("/sys/fs/cgroup/blkio", cg))
			}
		}

		if pid := findPausePIDByUID(p.UID); pid > 0 {
			pm.NetworkRxBytes, pm.NetworkTxBytes, _ = readNetDevForPID(pid)
		}

		s.Store.Add(types.Key{
			Kind:       types.KindPod,
			Node:       s.NodeName,
			Namespace:  p.Namespace,
			Deployment: p.Deployment,
			Pod:        p.Name,
		}, pm)
	}
}

// ---- helpers ----

func readNodeMemUsed() (uint64, error) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var total, avail uint64
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := s.Text()
		if strings.HasPrefix(line, "MemTotal:") {
			fields := strings.Fields(line)
			v, _ := strconv.ParseUint(fields[1], 10, 64)
			total = v * 1024
		}
		if strings.HasPrefix(line, "MemAvailable:") {
			fields := strings.Fields(line)
			v, _ := strconv.ParseUint(fields[1], 10, 64)
			avail = v * 1024
		}
	}
	if total == 0 {
		return 0, errors.New("MemTotal=0")
	}
	return total - avail, nil
}

func readNodeNetBytes() (rx, tx uint64, _ error) {
	f, err := os.Open("/proc/net/dev")
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if !strings.Contains(line, ":") {
			continue
		}
		parts := strings.Split(line, ":")
		if len(parts) != 2 {
			continue
		}
		iface := strings.TrimSpace(parts[0])
		if iface == "lo" {
			continue
		}
		fields := strings.Fields(parts[1])
		if len(fields) < 16 {
			continue
		}
		r, _ := strconv.ParseUint(fields[0], 10, 64)
		t, _ := strconv.ParseUint(fields[8], 10, 64)
		rx += r
		tx += t
	}
	return
}

func readNetDevForPID(pid int) (rx, tx uint64, _ error) {
	path := filepath.Join("/proc", strconv.Itoa(pid), "net", "dev")
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if !strings.Contains(line, ":") {
			continue
		}
		parts := strings.Split(line, ":")
		if len(parts) != 2 {
			continue
		}
		iface := strings.TrimSpace(parts[0])
		if iface == "lo" {
			continue
		}
		fields := strings.Fields(parts[1])
		if len(fields) < 16 {
			continue
		}
		r, _ := strconv.ParseUint(fields[0], 10, 64)
		t, _ := strconv.ParseUint(fields[8], 10, 64)
		rx += r
		tx += t
	}
	return
}

func sanitizeUID(uid string) string { return strings.ReplaceAll(strings.ToLower(uid), "-", "_") }

func findPodCgroupPath(uid string) string {
	base := "/sys/fs/cgroup"
	target := "pod" + sanitizeUID(uid)
	var found string
	filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if strings.Contains(path, target) {
			found = path
			return errors.New("found")
		}
		return nil
	})
	return found
}

func findPausePIDByUID(uid string) int {
	tgt := "pod" + sanitizeUID(uid)
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid := e.Name()
		if _, err := strconv.Atoi(pid); err != nil {
			continue
		}
		cg, err := os.ReadFile(filepath.Join("/proc", pid, "cgroup"))
		if err != nil {
			continue
		}
		if !strings.Contains(string(cg), tgt) {
			continue
		}
		cmd, _ := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
		if strings.Contains(string(cmd), "pause") {
			v, _ := strconv.Atoi(pid)
			return v
		}
	}
	for _, e := range entries {
		pid := e.Name()
		if _, err := strconv.Atoi(pid); err != nil {
			continue
		}
		cg, err := os.ReadFile(filepath.Join("/proc", pid, "cgroup"))
		if err != nil {
			continue
		}
		if strings.Contains(string(cg), tgt) {
			v, _ := strconv.Atoi(pid)
			return v
		}
	}
	return 0
}
