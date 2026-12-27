package processes

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Process is one running process. Start identifies it together with PID,
// because the system reuses PIDs.
type Process struct {
	PID     int      `json:"pid"`
	Parent  int      `json:"ppid"`
	Start   string   `json:"start"`
	Name    string   `json:"name"`
	User    string   `json:"user"`
	Command string   `json:"command"`
	State   string   `json:"state"`
	CPU     float64  `json:"cpu"` // percent of the whole server
	Memory  int64    `json:"memory"`
	Ports   []string `json:"ports,omitempty"`
	Kernel  bool     `json:"kernel,omitempty"`
	// Link marks processes that carry copycat's own connection.
	Link bool `json:"link,omitempty"`

	ticks uint64
}

// Snapshot is the state of the server at one moment.
type Snapshot struct {
	// Average means CPU figures cover each process's lifetime, not this moment.
	Average   bool       `json:"average"`
	CPU       float64    `json:"cpu"`
	Cores     int        `json:"cores"`
	MemTotal  int64      `json:"memTotal"`
	MemUsed   int64      `json:"memUsed"` // 0 when unknown
	Load      []float64  `json:"load"`
	Uptime    int64      `json:"uptime"`
	Processes []*Process `json:"processes"`

	total, idle uint64
	hasPorts    bool
}

// sections splits output at "@@name" lines. Anything printed before the first
// one, such as a greeting from the user's shell, is dropped.
func sections(out string) map[string][]string {
	found, name := map[string][]string{}, ""
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\r\n")
		if rest, ok := strings.CutPrefix(line, "@@"); ok {
			var args string
			name, args, _ = strings.Cut(rest, " ")
			found[name] = strings.Fields(args)
		} else if name != "" {
			found[name] = append(found[name], line)
		}
	}
	return found
}

func parse(out string) *Snapshot {
	sec := sections(out)
	s := &Snapshot{Load: []float64{}, Processes: []*Process{}}
	var own []string
	if head, ok := sec["linux"]; ok {
		own = head
		s.linux(sec, head)
	} else if head, ok := sec["ps-only"]; ok {
		own = head
		s.plain(sec)
	}
	if len(own) >= 2 {
		s.markOwn(num[int](own[0]), num[int](own[1]))
	}
	return s
}

func num[T int | int64 | uint64](s string) T {
	n, _ := strconv.ParseUint(s, 10, 63)
	return T(n)
}

func float(s string) float64 {
	f, _ := strconv.ParseFloat(s, 64)
	return f
}

func (s *Snapshot) linux(sec map[string][]string, head []string) {
	page := int64(4096)
	if len(head) > 2 {
		page = num[int64](head[2])
	}
	for _, line := range sec["cpu"] {
		f := strings.Fields(line)
		if f[0] != "cpu" {
			s.Cores++
			continue
		}
		// user nice system idle iowait irq softirq steal; the guest columns
		// after them are already included in user and nice.
		for i, v := range f[1:min(len(f), 9)] {
			s.total += num[uint64](v)
			if i == 3 || i == 4 {
				s.idle += num[uint64](v)
			}
		}
	}
	mem := map[string]int64{}
	for _, line := range sec["mem"] {
		if f := strings.Fields(line); len(f) >= 2 {
			mem[f[0]] = num[int64](f[1]) * 1024
		}
	}
	available, ok := mem["MemAvailable:"]
	if !ok {
		available = mem["MemFree:"] + mem["Buffers:"] + mem["Cached:"]
	}
	s.MemTotal, s.MemUsed = mem["MemTotal:"], mem["MemTotal:"]-available
	if l := sec["load"]; len(l) > 0 {
		for _, v := range strings.Fields(l[0])[:3] {
			s.Load = append(s.Load, float(v))
		}
	}
	if l := sec["uptime"]; len(l) > 0 {
		up, _, _ := strings.Cut(l[0], ".")
		s.Uptime = num[int64](up)
	}

	type about struct{ user, command string }
	info := map[int]about{}
	for _, line := range sec["ps"] {
		pid, rest := field(line)
		user, command := field(rest)
		info[num[int](pid)] = about{user, command}
	}
	byPID := map[int]*Process{}
	for _, line := range sec["stat"] {
		p := parseStat(line, page)
		if p == nil {
			continue
		}
		a := info[p.PID]
		p.User, p.Command = a.user, clip(a.command)
		p.Name = fullName(p.Name, a.command)
		p.Kernel = p.PID == 2 || p.Parent == 2
		byPID[p.PID] = p
		s.Processes = append(s.Processes, p)
	}
	if lines, ok := sec["ports"]; ok {
		s.hasPorts = true
		for pid, ports := range parsePorts(lines) {
			if p := byPID[pid]; p != nil {
				p.Ports = ports
			}
		}
	}
}

// parseStat reads /proc/PID/stat: "12 (name) S 1 ...". The name can contain
// spaces and brackets, so the last ")" ends it.
func parseStat(line string, page int64) *Process {
	open, end := strings.Index(line, " ("), strings.LastIndex(line, ") ")
	if open < 0 || end < open {
		return nil
	}
	f := strings.Fields(line[end+2:]) // f[0] is field 3 of the manual page
	pid := num[int](line[:open])
	if len(f) < 22 || pid == 0 {
		return nil
	}
	return &Process{
		PID: pid, Name: line[open+2 : end], State: f[0], Parent: num[int](f[1]),
		ticks: num[uint64](f[11]) + num[uint64](f[12]),
		Start: f[19], Memory: num[int64](f[21]) * page,
	}
}

// fullName undoes the kernel's 15 character limit on names when the command
// shows the rest.
func fullName(name, command string) string {
	first, _, _ := strings.Cut(command, " ")
	if base := path.Base(strings.TrimSuffix(first, ":")); len(name) == 15 && strings.HasPrefix(base, name) {
		return base
	}
	return name
}

func field(s string) (first, rest string) {
	first, rest, _ = strings.Cut(strings.TrimLeft(s, " "), " ")
	return first, strings.TrimLeft(rest, " ")
}

func clip(s string) string {
	if len(s) > 4000 {
		return strings.ToValidUTF8(s[:4000], "") + "…"
	}
	return s
}

var (
	ssPID      = regexp.MustCompile(`pid=(\d+)`)
	netstatPID = regexp.MustCompile(`\s(\d+)/`)
)

// parsePorts reads the output of ss or netstat. Both start with the protocol
// and show the local address before the remote one.
func parsePorts(lines []string) map[int][]string {
	found := map[int][]string{}
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) < 5 || !(strings.HasPrefix(f[0], "tcp") || strings.HasPrefix(f[0], "udp")) {
			continue
		}
		local, pids := f[4], ssPID.FindAllStringSubmatch(line, -1)
		if _, err := strconv.Atoi(f[1]); err == nil { // netstat has no state here
			local, pids = f[3], netstatPID.FindAllStringSubmatch(line, -1)
		}
		port := local[strings.LastIndex(local, ":")+1:]
		if f[0][:3] == "udp" {
			port += "/udp"
		}
		for _, m := range pids {
			if pid := num[int](m[1]); !slices.Contains(found[pid], port) {
				found[pid] = append(found[pid], port)
			}
		}
	}
	for _, ports := range found {
		slices.SortFunc(ports, func(a, b string) int {
			pa, _, _ := strings.Cut(a, "/")
			pb, _, _ := strings.Cut(b, "/")
			return num[int](pa) - num[int](pb)
		})
	}
	return found
}

var (
	bootTime = regexp.MustCompile(`sec = (\d+)`)
	decimals = regexp.MustCompile(`\d+\.\d+`)
)

// plain handles macOS and the BSDs, which have no /proc.
func (s *Snapshot) plain(sec map[string][]string) {
	s.Average, s.Cores = true, 1
	var boot int64
	for _, line := range sec["sysctl"] {
		key, value, _ := strings.Cut(line, ":")
		if !strings.Contains(line, ":") {
			key, value, _ = strings.Cut(line, "=")
		}
		value = strings.TrimSpace(value)
		switch key {
		case "hw.ncpu":
			s.Cores = max(1, num[int](value))
		case "hw.memsize", "hw.physmem":
			s.MemTotal = max(s.MemTotal, num[int64](value))
		case "kern.boottime":
			if m := bootTime.FindStringSubmatch(value); m != nil {
				boot = num[int64](m[1])
			}
		case "vm.loadavg":
			for _, v := range decimals.FindAllString(value, 3) {
				s.Load = append(s.Load, float(v))
			}
		}
	}
	if now := sec["now"]; len(now) > 0 && boot > 0 {
		s.Uptime = num[int64](now[0]) - boot
	}
	names := map[int]string{}
	for _, line := range sec["comm"] {
		pid, name := field(line)
		names[num[int](pid)] = path.Base(name)
	}
	for _, line := range sec["full"] {
		f := strings.Fields(line)
		if len(f) < 12 {
			continue
		}
		p := &Process{PID: num[int](f[0]), Parent: num[int](f[1]), Memory: num[int64](f[2]) * 1024,
			CPU: float(f[3]) / float64(s.Cores), State: f[4][:1], User: f[5], Start: strings.Join(f[6:11], " ")}
		// Cut the command out of the line so its own spacing survives.
		rest := line
		for range 11 {
			_, rest = field(rest)
		}
		p.Command = clip(rest)
		if p.Name = names[p.PID]; p.Name == "" {
			p.Name = path.Base(f[11])
		}
		s.CPU += p.CPU
		s.Processes = append(s.Processes, p)
	}
	s.CPU = min(100, s.CPU)
}

// markOwn removes the processes that took this snapshot and marks the ones
// between them and PID 1, which carry copycat's connection.
func (s *Snapshot) markOwn(shell, parent int) {
	s.Processes = slices.DeleteFunc(s.Processes, func(p *Process) bool { return p.PID == shell || p.Parent == shell })
	byPID := map[int]*Process{}
	for _, p := range s.Processes {
		byPID[p.PID] = p
	}
	for p := byPID[parent]; p != nil && p.PID > 1 && !p.Link; p = byPID[p.Parent] {
		p.Link = true
	}
}

// measure works out CPU use since an earlier snapshot.
func (s *Snapshot) measure(before *Snapshot) {
	if s.Average || s.total <= before.total {
		return
	}
	span := float64(s.total - before.total)
	if idle := float64(s.idle) - float64(before.idle); idle >= 0 {
		s.CPU = max(0, 100*(1-idle/span))
	}
	type id struct {
		pid   int
		start string
	}
	old := map[id]uint64{}
	for _, p := range before.Processes {
		old[id{p.PID, p.Start}] = p.ticks
	}
	for _, p := range s.Processes {
		// A process missing from the earlier snapshot started since then, so
		// all of its time counts.
		if t := old[id{p.PID, p.Start}]; p.ticks >= t {
			p.CPU = min(100, 100*float64(p.ticks-t)/span)
		}
	}
}

// parseStop groups PIDs by outcome: sent, gone or denied.
func parseStop(out string) map[string][]int {
	found := map[string][]int{"sent": {}, "gone": {}, "denied": {}}
	for line := range strings.Lines(out) {
		outcome, pid := field(strings.TrimPrefix(strings.TrimSpace(line), "@@"))
		if _, ok := found[outcome]; ok {
			found[outcome] = append(found[outcome], num[int](pid))
		}
	}
	return found
}
