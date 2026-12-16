package sysinfo

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Read снимает состояние. CPU – средняя загрузка с прошлого вызова (первый раз 0).
func (s *Sampler) Read() Info {
	var in Info
	if b, err := os.ReadFile("/proc/stat"); err == nil {
		line, _, _ := strings.Cut(string(b), "\n")
		f := strings.Fields(line)
		var idle, total uint64
		for i, v := range f[1:] {
			n, _ := strconv.ParseUint(v, 10, 64)
			total += n
			if i == 3 || i == 4 { // idle, iowait
				idle += n
			}
		}
		s.mu.Lock()
		if s.total > 0 && total > s.total {
			in.CPU = 100 * (1 - float64(idle-s.idle)/float64(total-s.total))
		}
		s.idle, s.total = idle, total
		s.mu.Unlock()
	}
	if f, err := os.Open("/proc/meminfo"); err == nil {
		var avail uint64
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			k, v, _ := strings.Cut(sc.Text(), ":")
			n, _ := strconv.ParseUint(strings.Fields(v + " 0")[0], 10, 64)
			switch k {
			case "MemTotal":
				in.MemTotal = n << 10
			case "MemAvailable":
				avail = n << 10
			}
		}
		f.Close()
		if in.MemTotal > avail {
			in.MemUsed = in.MemTotal - avail
		}
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		f := strings.Fields(string(b))
		if len(f) >= 3 {
			in.Load = strings.Join(f[:3], " ")
		}
	}
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		in.Uptime, _ = strconv.ParseFloat(strings.Fields(string(b) + " 0")[0], 64)
	}
	in.Procs = map[string]bool{}
	for _, p := range Watched {
		in.Procs[p] = false
	}
	comms, _ := filepath.Glob("/proc/[0-9]*/comm")
	for _, c := range comms {
		b, err := os.ReadFile(c)
		if err != nil {
			continue
		}
		name := strings.TrimSpace(string(b))
		if _, ok := in.Procs[name]; ok {
			in.Procs[name] = true
		}
	}
	return in
}
