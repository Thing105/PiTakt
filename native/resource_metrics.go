package main

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type serviceSample struct {
	CPU  *float64 `json:"cpu"`
	RAM  *float64 `json:"ram"`
	GPU  *float64 `json:"gpu"`
	GRAM *float64 `json:"gram"`
}

type serviceCounters struct {
	group string
	at    time.Time
	cpu   *float64
	drm   map[drmEngine]drmCounter
}

func unsigned(text string) *float64 {
	value, err := strconv.ParseUint(strings.TrimSpace(text), 10, 64)
	if err != nil {
		return nil
	}
	return fp(float64(value))
}

func groupCPU(data string) *float64 {
	for _, line := range strings.Split(data, "\n") {
		if name, value, ok := strings.Cut(line, " "); ok && name == "usage_usec" {
			return unsigned(value)
		}
	}
	return nil
}

func (s *sampler) serviceMetrics(now time.Time, logicalCPUs int, gpu bool) map[string]serviceSample {
	if len(s.serviceGroups) == 0 {
		s.serviceCounters = nil
		return nil
	}
	if s.serviceCounters == nil {
		s.serviceCounters = make(map[string]serviceCounters, len(s.serviceGroups))
	}
	for unit := range s.serviceCounters {
		if s.serviceGroups[unit] == "" {
			delete(s.serviceCounters, unit)
		}
	}
	samples := make(map[string]serviceSample, len(s.serviceGroups))
	fdBudget := 256
	for unit, group := range s.serviceGroups {
		path := filepath.Join("/sys/fs/cgroup", group)
		previous := s.serviceCounters[unit]
		if previous.group != group {
			previous = serviceCounters{}
		}
		current := serviceCounters{group: group, at: now, cpu: groupCPU(read(filepath.Join(path, "cpu.stat")))}
		sample := serviceSample{RAM: unsigned(read(filepath.Join(path, "memory.current")))}
		if sample.RAM == nil {
			sample.RAM = residentMemory(groupPIDs(path, 128))
		}
		elapsed := now.Sub(previous.at)
		if previous.cpu != nil && current.cpu != nil && elapsed > 0 && *current.cpu >= *previous.cpu {
			sample.CPU = fp(hostCPUShare((*current.cpu-*previous.cpu)/1e6, elapsed.Seconds(), logicalCPUs))
		}
		if gpu && fdBudget > 0 {
			current.drm, sample.GRAM = groupDRM(path, &fdBudget)
			sample.GPU = engineUsage(previous.drm, current.drm, elapsed)
		}
		s.serviceCounters[unit] = current
		samples[unit] = sample
	}
	return samples
}

func residentMemory(pids []int) *float64 {
	var total *float64
	for _, pid := range pids {
		fields := strings.Fields(read("/proc/" + strconv.Itoa(pid) + "/statm"))
		if len(fields) < 2 {
			return nil
		}
		resident := unsigned(fields[1])
		if resident == nil {
			return nil
		}
		if total == nil {
			total = fp(0)
		}
		*total += *resident * float64(os.Getpagesize())
	}
	return total
}

func drmDevices(root string) []string {
	var paths []string
	for _, path := range files(filepath.Join(root, "card[0-9]*", "device")) {
		name := filepath.Base(filepath.Dir(path))
		if _, err := strconv.Atoi(strings.TrimPrefix(name, "card")); err == nil {
			paths = append(paths, path)
		}
	}
	return paths
}

func gpuMetrics(devices []string) (busy, used, total *float64) {
	for _, device := range devices {
		if value := unsigned(read(filepath.Join(device, "gpu_busy_percent"))); value != nil && *value <= 100 {
			if busy == nil || *value > *busy {
				busy = value
			}
		}
		usage := unsigned(read(filepath.Join(device, "mem_info_vram_used")))
		capacity := unsigned(read(filepath.Join(device, "mem_info_vram_total")))
		if usage != nil && capacity != nil && *capacity > 0 {
			if used == nil {
				used, total = fp(0), fp(0)
			}
			*used += *usage
			*total += *capacity
		}
	}
	return
}

type drmEngine struct {
	device, client, name string
}

type drmCounter struct {
	nanos, capacity uint64
}

func parseDRM(data string) (device, client string, engines map[string]drmCounter, vram *float64) {
	capacities := map[string]uint64{}
	var resident, allocated *float64
	for _, line := range strings.Split(data, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch {
		case key == "drm-pdev":
			device = value
		case key == "drm-client-id":
			client = value
		case key == "drm-resident-vram":
			resident = drmBytes(value)
		case key == "drm-memory-vram":
			allocated = drmBytes(value)
		case strings.HasPrefix(key, "drm-engine-capacity-"):
			capacities[strings.TrimPrefix(key, "drm-engine-capacity-")] = number(value)
		case strings.HasPrefix(key, "drm-engine-"):
			if raw, ok := strings.CutSuffix(value, " ns"); ok {
				if engines == nil {
					engines = make(map[string]drmCounter)
				}
				name := strings.TrimPrefix(key, "drm-engine-")
				engines[name] = drmCounter{nanos: number(raw)}
			}
		}
	}
	for name, counter := range engines {
		counter.capacity = max(1, capacities[name])
		engines[name] = counter
	}
	if resident != nil {
		vram = resident
	} else {
		vram = allocated
	}
	return
}

func drmBytes(value string) *float64 {
	parts := strings.Fields(value)
	if len(parts) != 2 {
		return nil
	}
	bytes := unsigned(parts[0])
	if bytes == nil {
		return nil
	}
	switch parts[1] {
	case "B", "bytes":
	case "KiB":
		*bytes *= 1024
	case "MiB":
		*bytes *= 1024 * 1024
	default:
		return nil
	}
	return bytes
}

func groupPIDs(group string, limit int) []int {
	pids := make([]int, 0, 8)
	walked := 0
	err := filepath.WalkDir(group, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		walked++
		if walked > 32 {
			return filepath.SkipAll
		}
		data, err := readCounterFile(filepath.Join(path, "cgroup.procs"))
		if err != nil {
			return err
		}
		for _, raw := range strings.Fields(data) {
			if pid, err := strconv.Atoi(raw); err == nil && pid > 0 {
				pids = append(pids, pid)
				if len(pids) > limit {
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	if err != nil || walked > 32 || len(pids) > limit {
		return nil
	}
	return pids
}

func readCounterFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	const limit = 8192
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if len(data) > limit {
		return "", io.ErrShortBuffer
	}
	return string(data), err
}

func groupDRM(group string, budget *int) (map[drmEngine]drmCounter, *float64) {
	counters := map[drmEngine]drmCounter{}
	clients := map[[2]string]bool{}
	var total *float64
	for _, pid := range groupPIDs(group, 32) {
		base := "/proc/" + strconv.Itoa(pid)
		dir, err := os.Open(base + "/fd")
		if err != nil {
			return nil, nil
		}
		names, err := dir.Readdirnames(min(65, *budget+1))
		dir.Close()
		if err != nil && err != io.EOF || len(names) > 64 || len(names) > *budget {
			*budget = max(0, *budget-len(names))
			return nil, nil
		}
		*budget -= len(names)
		for _, fd := range names {
			target, err := os.Readlink(base + "/fd/" + fd)
			if err != nil || !strings.HasPrefix(target, "/dev/dri/") {
				continue
			}
			data, err := readCounterFile(base + "/fdinfo/" + fd)
			if err != nil {
				return nil, nil
			}
			device, client, engines, vram := parseDRM(data)
			id := [2]string{device, client}
			if client == "" || clients[id] {
				continue
			}
			clients[id] = true
			for name, counter := range engines {
				counters[drmEngine{device, client, name}] = counter
			}
			if vram != nil {
				if total == nil {
					total = fp(0)
				}
				*total += *vram
			}
		}
	}
	return counters, total
}

func engineUsage(previous, current map[drmEngine]drmCounter, elapsed time.Duration) *float64 {
	if elapsed <= 0 {
		return nil
	}
	engines := map[[2]string]float64{}
	for engine, now := range current {
		if before, ok := previous[engine]; ok && now.nanos >= before.nanos {
			key := [2]string{engine.device, engine.name}
			engines[key] += 100 * float64(now.nanos-before.nanos) / (float64(elapsed) * float64(now.capacity))
		}
	}
	var result *float64
	for _, usage := range engines {
		if result == nil || usage > *result {
			result = fp(min(100, usage))
		}
	}
	return result
}
