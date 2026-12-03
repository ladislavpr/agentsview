package live

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// registryEntry is what Claude Code's session registry says about one
// running claude process.
type registryEntry struct {
	// status is the mapped live status, or empty for a value this package
	// does not know (the caller then falls back to heuristics).
	status    Status
	sessionID string
	cwd       string
	// transcriptPath is the session's transcript, or empty when it does not
	// exist (yet).
	transcriptPath string
}

// registry is Claude Code's session registry: one <pid>.json per running
// session (the data behind `claude agents`).
type registry struct {
	entries map[int]registryEntry
	// pids holds every PID with a registry file, parsed or not. Every real
	// session has one; helper processes also named claude (the browser
	// extension bridge, for one) do not. A half-written file still counts so
	// its session does not vanish for a scan.
	pids map[int]bool
}

var registryFileName = regexp.MustCompile(`^\d+\.json$`)

// registryStatus maps a registry status to a live status. Claude Code sets
// "waiting" only while a prompt actually blocks on the user.
func registryStatus(v any) Status {
	s, _ := v.(string)
	switch s {
	case "busy":
		return StatusWorking
	case "idle":
		return StatusIdle
	case "waiting":
		return StatusWaiting
	}
	return ""
}

// readRegistry reads the registry in dir, mapping each session cwd to its
// transcript under projectsDir. It returns nil when the directory does not
// exist (older Claude Code). It only reads.
func readRegistry(dir, projectsDir string) *registry {
	names, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	reg := &registry{entries: map[int]registryEntry{}, pids: map[int]bool{}}
	for _, e := range names {
		name := e.Name()
		if !registryFileName.MatchString(name) {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSuffix(name, ".json"))
		if err != nil {
			continue
		}
		reg.pids[pid] = true
		if filePID, entry, ok := readRegistryEntry(filepath.Join(dir, name), projectsDir); ok {
			reg.entries[filePID] = entry
		}
	}
	return reg
}

func readRegistryEntry(path, projectsDir string) (int, registryEntry, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, registryEntry{}, false
	}
	var raw map[string]any
	// Missing, half-written or not JSON: skip; the next scan reads it again.
	if err := json.Unmarshal(data, &raw); err != nil {
		return 0, registryEntry{}, false
	}
	pid, okPID := raw["pid"].(float64)
	sessionID, okID := raw["sessionId"].(string)
	cwd, okCwd := raw["cwd"].(string)
	if !okPID || !okID || !okCwd {
		return 0, registryEntry{}, false
	}
	entry := registryEntry{
		status:    registryStatus(raw["status"]),
		sessionID: sessionID,
		cwd:       cwd,
	}
	transcript := filepath.Join(projectDir(projectsDir, cwd), sessionID+".jsonl")
	if _, err := os.Stat(transcript); err == nil {
		entry.transcriptPath = transcript
	}
	return int(pid), entry, true
}

// sessionPIDs keeps the claude processes that are sessions: with a registry,
// the ones with a registry file; without one, all of them.
func sessionPIDs(pids []int, reg *registry) []int {
	if reg == nil {
		return pids
	}
	var kept []int
	for _, pid := range pids {
		if reg.pids[pid] {
			kept = append(kept, pid)
		}
	}
	return kept
}

// projectDir is the folder under projectsDir holding a working directory's
// transcripts.
func projectDir(projectsDir, cwd string) string {
	return filepath.Join(projectsDir, ProjectDirName(cwd))
}

// ProjectDirName is the name of the folder under Claude Code's projects
// directory that holds a working directory's transcripts. Claude Code
// replaces every UTF-16 code unit except ASCII letters and digits with "-",
// so dots, underscores and spaces map the same way and a character outside
// the Basic Multilingual Plane becomes two.
func ProjectDirName(cwd string) string {
	var b strings.Builder
	for _, r := range cwd {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r > 0xFFFF:
			b.WriteString("--")
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

// projectName is the last segment of a working directory, or the directory
// itself when it has none (the root).
func projectName(cwd string) string {
	parts := strings.FieldsFunc(cwd, func(r rune) bool { return r == '/' })
	if len(parts) == 0 {
		return cwd
	}
	return parts[len(parts)-1]
}
