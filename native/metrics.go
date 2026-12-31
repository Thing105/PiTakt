package main

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type object = map[string]any
type reading struct {
	body           object
	values         map[string]*float64
	now            time.Time
	processList    []taskRow
	cores          []*float64
	serviceGroups  map[string]string
	serviceSamples map[string]serviceSample
	frequencyMHz   *float64
}
type taskID struct {
	pid, tid int
	started  uint64
}
type taskRow struct {
	PID     int      `json:"pid"`
	TID     int      `json:"tid,omitempty"`
	Name    string   `json:"name"`
	CPU     *float64 `json:"cpu"`
	RSS     int64    `json:"rss"`
	Started uint64   `json:"started,omitempty"`
	Service string   `json:"service,omitempty"`
	Watched string   `json:"watched,omitempty"`
}
type sampler struct {
	last, lastProcesses                time.Time
	cpus                               map[string][]uint64
	tasks                              map[taskID]uint64
	network                            map[string][2]uint64
	host, release, model, architecture string
	firmware                           string
	hz                                 float64
	serviceReader                      serviceReader
	lastFirmware, lastServices         time.Time
	voltage, throttle, thermalLimit    any
	units                              []string
	serviceStates                      map[string]string
	serviceGroups                      map[string]string
	serviceCounters                    map[string]serviceCounters
	gpuDevices                         []string
	gpuScan                            time.Time
}

func read(path string) string {
	data, _ := os.ReadFile(path)
	return strings.Trim(string(data), "\x00\r\n \t")
}
func number(text string) uint64   { n, _ := strconv.ParseUint(text, 10, 64); return n }
func decimal(text string) float64 { v, _ := strconv.ParseFloat(text, 64); return v }
func fp(v float64) *float64       { return &v }
func fraction(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return 100 * float64(used) / float64(total)
}
func subtract(value, prior uint64) uint64 {
	if value >= prior {
		return value - prior
	}
	return 0
}

func newSampler() *sampler {
	host, _ := os.Hostname()
	s := &sampler{host: host, release: "Linux", model: read("/proc/device-tree/model")}
	var uname syscall.Utsname
	if syscall.Uname(&uname) == nil {
		for _, x := range uname.Machine {
			if x == 0 {
				break
			}
			s.architecture += string(byte(x))
		}
	}
	if s.model == "" {
		s.model = read("/sys/class/dmi/id/product_name")
	}
	if s.model == "" {
		s.model = s.architecture
	}
	for _, line := range strings.Split(read("/etc/os-release"), "\n") {
		if value, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			s.release = strings.Trim(value, "\"")
			break
		}
	}
	s.firmware, _ = exec.LookPath("vcgencmd")
	s.hz = clockTicks()
	return s
}

// Linux exposes the user-space clock tick divisor through AT_CLKTCK.
func clockTicks() float64 {
	return auxClockTicks()
}

func (s *sampler) cpu() (*float64, []*float64) {
	current := map[string][]uint64{}
	names := []string{}
	for _, line := range strings.Split(read("/proc/stat"), "\n") {
		f := strings.Fields(line)
		if len(f) < 6 || !strings.HasPrefix(f[0], "cpu") {
			break
		}
		ticks := []uint64{}
		for _, text := range f[1:min(len(f), 9)] {
			ticks = append(ticks, number(text))
		}
		current[f[0]] = ticks
		names = append(names, f[0])
	}
	cores := make([]*float64, 0, len(names))
	var overall *float64
	for _, name := range names {
		cur, prev := current[name], s.cpus[name]
		var usage *float64
		if len(cur) == len(prev) {
			var total, idle uint64
			for i, ticks := range cur {
				delta := subtract(ticks, prev[i])
				total += delta
				if i == 3 || i == 4 {
					idle += delta
				}
			}
			usage = fp(fraction(subtract(total, idle), total))
		}
		if name == "cpu" {
			overall = usage
		} else {
			cores = append(cores, usage)
		}
	}
	s.cpus = current
	return overall, cores
}

func files(glob string) []string { list, _ := filepath.Glob(glob); return list }

func temperature() *float64 {
	var highest *float64
	add := func(path string) {
		raw := read(path)
		value, err := strconv.ParseFloat(raw, 64)
		value /= 1000
		if err == nil && value > -50 && value < 180 && (highest == nil || value > *highest) {
			highest = fp(value)
		}
	}
	for _, base := range files("/sys/class/thermal/thermal_zone*") {
		switch read(base + "/type") {
		case "cpu-thermal", "cpu_thermal", "x86_pkg_temp", "soc_thermal":
			add(base + "/temp")
		}
	}
	if highest == nil {
		for _, base := range files("/sys/class/hwmon/hwmon*") {
			switch read(base + "/name") {
			case "cpu_thermal", "coretemp", "k10temp", "zenpower", "soc_thermal":
				for _, path := range files(base + "/temp*_input") {
					add(path)
				}
			}
		}
	}
	return highest
}

func frequency() *float64 {
	paths := files("/sys/devices/system/cpu/cpu[0-9]*/cpufreq/scaling_cur_freq")
	var total float64
	count := 0
	for _, path := range paths {
		if n := decimal(read(path)); n > 0 {
			total += n / 1000
			count++
		}
	}
	if count == 0 {
		for _, line := range strings.Split(read("/proc/cpuinfo"), "\n") {
			name, value, ok := strings.Cut(line, ":")
			if ok && strings.TrimSpace(name) == "cpu MHz" {
				if n := decimal(strings.TrimSpace(value)); n > 0 {
					total += n
					count++
				}
			}
		}
	}
	if count == 0 {
		return nil
	}
	return fp(total / float64(count))
}

func (s *sampler) interfaces(seconds float64, details bool) ([]object, *float64, *float64) {
	out := []object{}
	info := map[string]net.Interface{}
	if details {
		list, _ := net.Interfaces()
		for _, nic := range list {
			info[nic.Name] = nic
		}
	}
	current := map[string][2]uint64{}
	var download, upload *float64
	lines := strings.Split(read("/proc/net/dev"), "\n")
	for _, line := range lines[min(2, len(lines)):] {
		name, values, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		f := strings.Fields(values)
		if name == "lo" || len(f) < 9 {
			continue
		}
		rx, tx := number(f[0]), number(f[8])
		current[name] = [2]uint64{rx, tx}
		var down, up *float64
		if old, found := s.network[name]; found && seconds > 0 {
			if rx >= old[0] {
				down = fp(float64(rx-old[0]) / seconds)
				if download == nil {
					download = fp(0)
				}
				*download += *down
			}
			if tx >= old[1] {
				up = fp(float64(tx-old[1]) / seconds)
				if upload == nil {
					upload = fp(0)
				}
				*upload += *up
			}
		}
		if details {
			nic := info[name]
			addresses := []string{}
			addrs, _ := nic.Addrs()
			for _, addr := range addrs {
				ip, _, _ := strings.Cut(addr.String(), "/")
				if address := net.ParseIP(ip); address != nil && address.To4() == nil && address.IsLinkLocalUnicast() {
					ip += "%" + name
				}
				addresses = append(addresses, ip)
			}
			out = append(out, object{"name": name, "up": nic.Flags&net.FlagUp != 0, "addresses": addresses,
				"rx": rx, "tx": tx, "download": down, "upload": up})
		}
	}
	s.network = current
	return out, download, upload
}

func rank(rows []taskRow, count int, byRAM bool) []taskRow {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if byRAM {
			return a.RSS > b.RSS
		}
		if a.CPU == nil {
			return false
		}
		return b.CPU == nil || *a.CPU > *b.CPU
	})
	return rows[:min(count, len(rows)):min(count, len(rows))]
}

func hostCPUShare(cpuSeconds, elapsed float64, logicalCPUs int) float64 {
	return min(100, 100*cpuSeconds/(elapsed*float64(max(1, logicalCPUs))))
}

func (s *sampler) processes(c settings, seconds float64, logicalCPUs int) (object, int, int, []taskRow) {
	entries, _ := os.ReadDir("/proc")
	current := map[taskID]uint64{}
	rows, threads := []taskRow{}, []taskRow{}
	count, threadCount := 0, 0
	collect := func(path string, pid, tid int) (taskRow, int, bool) {
		text := read(path + "/stat")
		left, right, ok := strings.Cut(text, "(")
		_ = left
		end := strings.LastIndexByte(right, ')')
		if !ok || end < 0 {
			return taskRow{}, 0, false
		}
		f := strings.Fields(right[end+1:])
		if len(f) < 22 {
			return taskRow{}, 0, false
		}
		row := taskRow{PID: pid, TID: tid, Name: strings.ToValidUTF8(right[:end], "�"),
			RSS: int64(number(f[21])) * int64(os.Getpagesize()), Started: number(f[19])}
		if c.Modules.Processes {
			key := taskID{pid, tid, row.Started}
			ticks := number(f[11]) + number(f[12])
			if len(current) < 4096 {
				current[key] = ticks
			}
			if last, ok := s.tasks[key]; ok && seconds > 0 && ticks >= last {
				row.CPU = fp(hostCPUShare(float64(ticks-last)/s.hz, seconds, logicalCPUs))
			}
		}
		return row, int(number(f[17])), true
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		count++
		path := "/proc/" + entry.Name()
		row, n, ok := collect(path, pid, 0)
		if !ok {
			continue
		}
		threadCount += n
		if !c.Modules.Processes {
			continue
		}
		if len(rows) < 4096 {
			rows = append(rows, row)
		}
		if !c.Modules.Threads {
			continue
		}
		taskEntries, _ := os.ReadDir(path + "/task")
		for _, t := range taskEntries {
			if len(threads) >= 4096 {
				break
			}
			tid, err := strconv.Atoi(t.Name())
			if err != nil {
				continue
			}
			tr, _, ok := collect(path+"/task/"+t.Name(), pid, tid)
			if ok {
				tr.Name = row.Name
				threads = append(threads, tr)
			}
		}
	}
	s.tasks = current
	ram := append([]taskRow{}, rows...)
	top := max(c.Top, 10)
	cpu := rank(rows, top, false)
	ram = rank(ram, top, true)
	return object{"cpu": cpu, "ram": ram, "threads": rank(threads, top, false)}, count, threadCount, rows
}

func command(path string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, path, args...).Output()
	return strings.TrimSpace(string(out))
}

func (s *sampler) sample(c settings, dashboard bool) reading {
	now := time.Now()
	seconds := now.Sub(s.last).Seconds()
	if s.last.IsZero() {
		seconds = 0
	}
	s.last = now
	cpu, cores := s.cpu()
	m := map[string]uint64{}
	for _, line := range strings.Split(read("/proc/meminfo"), "\n") {
		key, value, _ := strings.Cut(line, ":")
		f := strings.Fields(value)
		if len(f) > 0 {
			m[key] = number(f[0]) * 1024
		}
	}
	total := m["MemTotal"]
	cache := m["Cached"] + m["SReclaimable"]
	available, ok := m["MemAvailable"]
	if !ok {
		available = m["MemFree"] + m["Buffers"] + cache
	}
	available = min(available, total)
	swap := subtract(m["SwapTotal"], m["SwapFree"])
	var fs syscall.Statfs_t
	_ = syscall.Statfs(c.Mount, &fs)
	size := uint64(fs.Frsize)
	free, used := fs.Bavail*size, subtract(fs.Blocks, fs.Bfree)*size
	var rows object
	var count, threadCount int
	var processList []taskRow
	if dashboard {
		rows, count, threadCount, processList = s.processes(c, now.Sub(s.lastProcesses).Seconds(), len(cores))
		s.lastProcesses = now
	} else {
		s.tasks = nil
		rows = object{"cpu": []taskRow{}, "ram": []taskRow{}, "threads": []taskRow{}}
	}
	load := []float64{0, 0, 0}
	if f := strings.Fields(read("/proc/loadavg")); len(f) >= 3 {
		for i := range load {
			load[i] = decimal(f[i])
		}
	}
	var uptime float64
	if f := strings.Fields(read("/proc/uptime")); len(f) > 0 {
		uptime = decimal(f[0])
	}
	network := []object{}
	var down, up *float64
	if c.Modules.Network {
		network, down, up = s.interfaces(seconds, dashboard)
	}
	if c.Modules.Firmware && s.firmware != "" && now.Sub(s.lastFirmware) >= 10*time.Second {
		s.lastFirmware = now
		s.voltage, s.throttle, s.thermalLimit = nil, nil, nil
		out := command(s.firmware, "get_throttled")
		if _, value, ok := strings.Cut(out, "="); ok {
			if bits, err := strconv.ParseUint(value, 0, 64); err == nil {
				s.voltage = bits&1 != 0
				s.throttle = bits&4 != 0
				s.thermalLimit = bits&8 != 0
			}
		}
	}
	services := map[string]string{}
	if c.Modules.Services && len(c.Services) > 0 {
		if now.Sub(s.lastServices) >= 5*time.Second || !slices.Equal(s.units, c.Services) {
			s.lastServices = now
			s.units = c.Services
			s.serviceStates, s.serviceGroups = s.serviceReader.states(c.Services)
		}
		services = s.serviceStates
	} else {
		s.units, s.serviceGroups, s.serviceStates = nil, nil, nil
	}
	gpuHistory := c.History.Enabled && (slices.Contains(c.History.Fields, "gpu") || slices.Contains(c.History.Fields, "gram"))
	var gpu, gram, gramTotal *float64
	if c.ShowGPU || c.ShowGRAM || gpuHistory {
		if now.Sub(s.gpuScan) >= 30*time.Second {
			s.gpuDevices, s.gpuScan = drmDevices("/sys/class/drm"), now
		}
		gpu, gram, gramTotal = gpuMetrics(s.gpuDevices)
	}
	serviceSamples := s.serviceMetrics(now, len(cores), gpuHistory && len(s.gpuDevices) > 0)
	temp, mhz := temperature(), frequency()
	metrics := map[string]*float64{"cpu": cpu, "temperature": temp, "ram": fp(fraction(total-available, total)),
		"swap": fp(fraction(swap, m["SwapTotal"])), "disk": fp(fraction(used, used+free)), "download": down, "upload": up,
		"gpu": gpu, "gram": gram}
	body := object{"host": s.host, "os": s.release, "model": s.model, "arch": s.architecture, "time": now.Unix(),
		"uptime": uint64(uptime), "cpu": cpu, "cores": cores, "mhz": mhz, "load": load, "temperature": temp,
		"voltage": s.voltage, "throttle": s.throttle, "limit": s.thermalLimit, "ram": metrics["ram"], "swap": metrics["swap"],
		"swap_used": swap, "swap_total": m["SwapTotal"], "disk": metrics["disk"], "memory": object{"total": total, "used": total - available, "available": available, "cache": cache},
		"storage": object{"total": fs.Blocks * size, "free": free, "used": used, "mount": c.Mount}, "network": network,
		"download": down, "upload": up, "services": services, "service_metrics": serviceSamples,
		"gpu": gpu, "gram": gram, "gram_total": gramTotal, "show_gpu": c.ShowGPU, "show_gram": c.ShowGRAM,
		"top": rows, "threads": threadCount, "processes": count}
	return reading{body: body, values: metrics, now: now, processList: processList, cores: cores,
		serviceGroups: s.serviceGroups, serviceSamples: serviceSamples, frequencyMHz: mhz}
}
