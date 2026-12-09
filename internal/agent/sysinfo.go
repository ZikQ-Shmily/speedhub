package agent

import (
	"bufio"
	"context"
	"net"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"openwrt-speedhub/internal/protocol"
)

// AgentVersion is injected at build time via -ldflags.
var AgentVersion = "v1.0.0"

var (
	reDockerBridge = regexp.MustCompile(`^br-[0-9a-f]{12}$`)
	reOpenWrtRev   = regexp.MustCompile(`\s+r[0-9]+-[0-9a-fA-F]+.*$`)
)

// CPUSampler tracks CPU usage deltas from /proc/stat.
type CPUSampler struct {
	mu        sync.Mutex
	prevIdle  uint64
	prevTotal uint64
	inited    bool
}

// Sample returns the CPU usage percentage since the previous sample.
func (c *CPUSampler) Sample() float64 {
	idle, total, ok := readProcStat()
	if !ok {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.inited {
		c.prevIdle = idle
		c.prevTotal = total
		c.inited = true
		return 0
	}
	deltaIdle := idle - c.prevIdle
	deltaTotal := total - c.prevTotal
	c.prevIdle = idle
	c.prevTotal = total
	if deltaTotal == 0 {
		return 0
	}
	usage := (1.0 - float64(deltaIdle)/float64(deltaTotal)) * 100.0
	if usage < 0 {
		usage = 0
	}
	if usage > 100 {
		usage = 100
	}
	return round1(usage)
}

func readProcStat() (idle, total uint64, ok bool) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	if !scanner.Scan() {
		return 0, 0, false
	}
	fields := strings.Fields(scanner.Text())
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, false
	}
	var vals []uint64
	for _, s := range fields[1:] {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			continue
		}
		vals = append(vals, v)
		total += v
	}
	if len(vals) >= 4 {
		idle = vals[3]
		if len(vals) >= 5 {
			idle += vals[4] // iowait
		}
	}
	return idle, total, total > 0
}

// StartPeakCPUMonitor samples CPU every 500ms until ctx is cancelled and returns a getter for peak %.
func StartPeakCPUMonitor(ctx context.Context) func() float64 {
	sampler := &CPUSampler{}
	_ = sampler.Sample()

	var mu sync.Mutex
	var peak float64

	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cur := sampler.Sample()
				mu.Lock()
				if cur > peak {
					peak = cur
				}
				mu.Unlock()
			}
		}
	}()

	return func() float64 {
		mu.Lock()
		defer mu.Unlock()
		return round1(peak)
	}
}

// ReadMemPct returns memory utilization percentage from /proc/meminfo.
func ReadMemPct() float64 {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()

	var total, avail, free, buffers, cached uint64
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		val, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSuffix(fields[0], ":") {
		case "MemTotal":
			total = val
		case "MemAvailable":
			avail = val
		case "MemFree":
			free = val
		case "Buffers":
			buffers = val
		case "Cached":
			cached = val
		}
	}
	if total == 0 {
		return 0
	}
	if avail == 0 {
		avail = free + buffers + cached
	}
	if avail > total {
		avail = total
	}
	return round1(float64(total-avail) / float64(total) * 100.0)
}

// ReadUptimeSec reads Linux uptime in seconds from /proc/uptime.
func ReadUptimeSec() int64 {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(b))
	if len(fields) == 0 {
		return 0
	}
	f, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0
	}
	return int64(f)
}

// IsOpenWrt reports whether the host runs OpenWrt.
func IsOpenWrt() bool {
	_, err := os.Stat("/etc/openwrt_release")
	return err == nil
}

// ReadOSType returns "openwrt" or "linux".
func ReadOSType() string {
	if IsOpenWrt() {
		return "openwrt"
	}
	return "linux"
}

// ReadOSInfo returns a human-readable OS name and version for OpenWrt or general Linux.
func ReadOSInfo() string {
	if b, err := os.ReadFile("/etc/openwrt_release"); err == nil {
		var desc, rel string
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "DISTRIB_DESCRIPTION=") {
				desc = strings.Trim(strings.TrimPrefix(line, "DISTRIB_DESCRIPTION="), `"' `)
			} else if strings.HasPrefix(line, "DISTRIB_RELEASE=") {
				rel = strings.Trim(strings.TrimPrefix(line, "DISTRIB_RELEASE="), `"' `)
			}
		}
		if desc != "" {
			return strings.TrimSpace(reOpenWrtRev.ReplaceAllString(desc, ""))
		}
		if rel != "" {
			return "OpenWrt " + strings.TrimSpace(reOpenWrtRev.ReplaceAllString(rel, ""))
		}
		return "OpenWrt"
	}

	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		var pretty, name, ver string
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "PRETTY_NAME=") {
				pretty = strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), `"' `)
			} else if strings.HasPrefix(line, "NAME=") {
				name = strings.Trim(strings.TrimPrefix(line, "NAME="), `"' `)
			} else if strings.HasPrefix(line, "VERSION_ID=") {
				ver = strings.Trim(strings.TrimPrefix(line, "VERSION_ID="), `"' `)
			}
		}
		if pretty != "" {
			return pretty
		}
		if name != "" {
			if ver != "" {
				return name + " " + ver
			}
			return name
		}
	}

	return "Linux"
}

// ReadModel discovers the hardware model on OpenWrt routers, ARM SBCs, or x86 Linux hosts/VMs.
func ReadModel() string {
	candidates := []string{
		"/tmp/sysinfo/model",
		"/proc/device-tree/model",
		"/sys/devices/virtual/dmi/id/product_name",
	}
	ignoreList := map[string]bool{
		"Default string":        true,
		"To Be Filled By O.E.M.": true,
		"System Product Name":   true,
		"Not Specified":         true,
	}
	for _, path := range candidates {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		s := strings.TrimSpace(strings.ReplaceAll(string(b), "\x00", ""))
		if s != "" && !ignoreList[s] {
			return s
		}
	}
	if cpu := readCPUModel(); cpu != "" {
		return cpu
	}
	return runtime.GOOS + "/" + runtime.GOARCH
}

func readCPUModel() string {
	f, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "model name") || strings.HasPrefix(line, "Hardware") {
			parts := strings.SplitN(line, ":", 2)
			if len(parts) == 2 {
				if v := strings.TrimSpace(parts[1]); v != "" {
					return v
				}
			}
		}
	}
	return ""
}

// ReadArch returns the target CPU architecture.
func ReadArch() string {
	if b, err := os.ReadFile("/etc/openwrt_release"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "DISTRIB_ARCH=") {
				parts := strings.SplitN(line, "=", 2)
				if len(parts) == 2 {
					if v := strings.Trim(parts[1], `"' `); v != "" {
						return v
					}
				}
			}
		}
	}
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	case "arm":
		return "armv7l"
	default:
		return runtime.GOARCH
	}
}

func isIgnoredVirtualIface(name string) bool {
	prefixes := []string{"veth", "docker", "cni", "flannel", "cali", "kube", "virbr", "podman"}
	for _, p := range prefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return reDockerBridge.MatchString(name)
}

// DiscoverInterfaces lists active non-loopback interfaces with IPv4 addresses.
func DiscoverInterfaces() []protocol.NetInterface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return []protocol.NetInterface{}
	}
	out := make([]protocol.NetInterface, 0)
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagLoopback != 0 || ifc.Flags&net.FlagUp == 0 {
			continue
		}
		if isIgnoredVirtualIface(ifc.Name) {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		var ipv4 string
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLinkLocalUnicast() {
				continue
			}
			ipv4 = v4.String()
			break
		}
		if ipv4 == "" {
			continue
		}
		out = append(out, protocol.NetInterface{
			Name:   ifc.Name,
			IP:     ipv4,
			Status: "up",
		})
	}
	return out
}

// FindInterfaceIP returns the first IPv4 address of the named interface.
func FindInterfaceIP(ifaceName string) string {
	if ifaceName == "" {
		return ""
	}
	ifc, err := net.InterfaceByName(ifaceName)
	if err != nil {
		return ""
	}
	addrs, err := ifc.Addrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		if ipNet, ok := a.(*net.IPNet); ok {
			if v4 := ipNet.IP.To4(); v4 != nil {
				return v4.String()
			}
		}
	}
	return ""
}

// DetectOokla checks whether official Ookla Speedtest CLI is available on the host.
func DetectOokla() (string, bool) {
	candidates := make([]string, 0, 3)
	if bin, err := exec.LookPath("speedtest"); err == nil {
		candidates = append(candidates, bin)
	}
	for _, fixed := range []string{"/usr/local/bin/speedtest", "/usr/bin/speedtest"} {
		if _, err := os.Stat(fixed); err == nil {
			candidates = append(candidates, fixed)
		}
	}

	seen := make(map[string]bool)
	for _, bin := range candidates {
		if seen[bin] {
			continue
		}
		seen[bin] = true
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		out, err := exec.CommandContext(ctx, bin, "--version").CombinedOutput()
		cancel()
		if err == nil && strings.Contains(strings.ToLower(string(out)), "ookla") {
			return bin, true
		}
	}
	return "", false
}

func round1(v float64) float64 {
	return float64(int64(v*10+0.5)) / 10.0
}

func round2(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100.0
}
