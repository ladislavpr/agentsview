package live

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// process is one row of the process tree.
type process struct {
	ppid int
	cpu  float64
	tty  string // normalized (/dev/...), empty when the process has none
	comm string
}

// psArgs lists every process with the columns the scanner needs. comm comes
// last because it may contain spaces (a macOS path inside an app bundle).
var psArgs = []string{"-eo", "pid,ppid,%cpu,tty,comm"}

var psLine = regexp.MustCompile(`^(\d+)\s+(\d+)\s+([\d.,]+)\s+(\S+)\s+(.+)$`)

// parseProcessTree parses `ps -eo pid,ppid,%cpu,tty,comm`. The header and
// lines that do not match are skipped. Some locales print the CPU share
// with a decimal comma.
func parseProcessTree(out string) map[int]process {
	tree := make(map[int]process)
	for line := range strings.SplitSeq(out, "\n") {
		m := psLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		pid, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		ppid, err := strconv.Atoi(m[2])
		if err != nil {
			continue
		}
		cpu, err := strconv.ParseFloat(strings.Replace(m[3], ",", ".", 1), 64)
		if err != nil {
			cpu = 0
		}
		tree[pid] = process{
			ppid: ppid,
			cpu:  cpu,
			tty:  normalizeTTY(m[4]),
			comm: strings.TrimSpace(m[5]),
		}
	}
	return tree
}

// normalizeTTY turns a ps or tmux tty into a device path; "?" and "??" (no
// terminal) become empty.
func normalizeTTY(tty string) string {
	tty = strings.TrimSpace(tty)
	if tty == "" || tty == "?" || tty == "??" {
		return ""
	}
	if strings.HasPrefix(tty, "/dev/") {
		return tty
	}
	return "/dev/" + tty
}

// commBase is the last path segment of a process command.
func commBase(comm string) string {
	if i := strings.LastIndex(comm, "/"); i >= 0 && i < len(comm)-1 {
		return comm[i+1:]
	}
	return comm
}

// claudePIDs returns the processes whose command is exactly "claude", sorted.
func claudePIDs(tree map[int]process) []int {
	var pids []int
	for pid, p := range tree {
		if commBase(p.comm) == "claude" {
			pids = append(pids, pid)
		}
	}
	slices.Sort(pids)
	return pids
}

// lsofArgs asks lsof for the cwd of exactly these processes:
//   - -a ANDs the filters. Without it lsof ORs them and inspects the cwd of
//     every process, which is slow and can hang on an unreachable network
//     drive.
//   - -b avoids kernel calls that can block, -n -P skip host and port
//     lookups, -w drops warnings.
func lsofArgs(pids []int) []string {
	list := make([]string, len(pids))
	for i, pid := range pids {
		list[i] = strconv.Itoa(pid)
	}
	return []string{"-a", "-b", "-n", "-P", "-w", "-p", strings.Join(list, ","), "-Fpn", "-d", "cwd"}
}

// parseLsofCwds parses `lsof -Fpn -d cwd` output: p<pid>, f<fd> and n<path>
// lines per process. The f lines are skipped.
func parseLsofCwds(out string) map[int]string {
	cwds := make(map[int]string)
	pid := -1
	for line := range strings.SplitSeq(out, "\n") {
		switch {
		case strings.HasPrefix(line, "p"):
			n, err := strconv.Atoi(line[1:])
			if err != nil {
				pid = -1
				continue
			}
			pid = n
		case strings.HasPrefix(line, "n") && pid >= 0:
			cwds[pid] = line[1:]
			pid = -1
		}
	}
	return cwds
}
