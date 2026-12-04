// Package legacy imports, once, the settings of the earlier version of the
// app (an Electron app): config.json and session-meta.json in its folder.
// It only reads those files; what it maps goes into the [live] table of
// config.toml and into live-meta.json, and the settings that belong to the
// browser go back to the UI.
package legacy

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.kenn.io/agentsview/internal/live/lifecycle"
	"go.kenn.io/agentsview/internal/live/livecfg"
)

// The earlier app's files, in its folder.
const (
	ConfigFile = "config.json"
	MetaFile   = "session-meta.json"
)

// maxFileBytes bounds what is read of either file.
const maxFileBytes = 8 << 20

// Why an import left something out.
const (
	// ReasonAlreadySet: the Live settings set their own value, or the
	// session has overrides already; those win.
	ReasonAlreadySet = "already_set"
	// ReasonUnsupportedTerminal: a terminal app new sessions cannot open
	// in here.
	ReasonUnsupportedTerminal = "unsupported_terminal"
	// ReasonInvalid: a value of the wrong type, or one the settings
	// refuse (a relative folder, a control character).
	ReasonInvalid = "invalid"
	// ReasonDefault: the earlier app's default, which would replace this
	// app's own.
	ReasonDefault = "default"
	// ReasonNotCarriedOver: a setting this app has no counterpart for.
	ReasonNotCarriedOver = "not_carried_over"
	// ReasonUnreadable: a file that cannot be read or is not a JSON
	// object.
	ReasonUnreadable = "unreadable"
	// ReasonFull: live-meta.json holds the most sessions it can.
	ReasonFull = "full"
)

// The earlier app's defaults (DEFAULT_CONFIG in its src/lib/config.ts). It
// saved its whole configuration, defaults included, so a default says
// nothing about what the user chose: the import leaves defaults out rather
// than let them replace this app's own.
const (
	earlierCreatePRPrompt        = "Please commit all your changes with a descriptive commit message, push the branch to origin, and create a pull request. Include a clear title and description of what changed and why."
	earlierTerminalApp           = "terminal-app"
	earlierAskBeforeAgentResume  = true
	earlierNotifications         = true
	earlierNotificationSound     = true
	earlierAlwaysNotify          = false
	earlierShowKeyboardHints     = true
	earlierStaleThresholdMinutes = 90
	earlierTerminalUseTmux       = false
)

// maxStaleThresholdMinutes bounds the stale threshold taken over: a week.
const maxStaleThresholdMinutes = 7 * 24 * 60

// Skip is something the import left out, and why.
type Skip struct {
	Key    string `json:"key" doc:"The earlier app's setting (a key of its config.json), or config.json or session-meta.json for a whole file or for title overrides"`
	Reason string `json:"reason" enum:"already_set,unsupported_terminal,invalid,default,not_carried_over,unreadable,full" doc:"already_set: the Live settings or the session's overrides have their own value, which wins; unsupported_terminal: a terminal app new sessions cannot open in; invalid: a value of the wrong type or one the settings refuse; default: the earlier app's default; not_carried_over: no counterpart here; unreadable: the file cannot be read; full: no room for more title overrides"`
	Count  int    `json:"count,omitempty" doc:"Sessions left out for this reason (session-meta.json)"`
}

// BrowserPrefs are the earlier app's settings that the UI keeps in the
// browser; a field is absent when the file had no valid value for it.
type BrowserPrefs struct {
	Notifications         *bool `json:"notifications,omitempty" doc:"Notify when a session needs attention"`
	NotificationSound     *bool `json:"notification_sound,omitempty" doc:"Play a sound with notifications"`
	AlwaysNotify          *bool `json:"always_notify,omitempty" doc:"Notify even while the app is in front"`
	ShowKeyboardHints     *bool `json:"show_keyboard_hints,omitempty" doc:"Show the keyboard shortcut hints"`
	StaleThresholdMinutes *int  `json:"stale_threshold_minutes,omitempty" doc:"Minutes without activity after which a session counts as stale"`
}

// Files are the earlier app's files as read.
type Files struct {
	// Found reports that either file exists.
	Found bool
	// config is config.json's members; nil when it is missing or
	// unreadable.
	config map[string]jsontext.Value
	// meta is session-meta.json's well-formed entries.
	meta map[string]lifecycle.Meta
	// metaInvalid counts its entries that are not title and description
	// strings.
	metaInvalid int
	// skipped names the unreadable files.
	skipped []Skip
}

// Read reads the earlier app's files in dir. A missing file is no error,
// nor is an unreadable one: it is reported as skipped.
func Read(dir string) Files {
	var f Files
	if data, found, err := readFile(filepath.Join(dir, ConfigFile)); found {
		f.Found = true
		if err == nil {
			err = json.Unmarshal(data, &f.config)
		}
		if err != nil || f.config == nil {
			f.config = nil
			f.skipped = append(f.skipped, Skip{Key: ConfigFile, Reason: ReasonUnreadable})
		}
	}
	if data, found, err := readFile(filepath.Join(dir, MetaFile)); found {
		f.Found = true
		var entries map[string]jsontext.Value
		if err == nil {
			err = json.Unmarshal(data, &entries)
		}
		if err != nil || entries == nil {
			f.skipped = append(f.skipped, Skip{Key: MetaFile, Reason: ReasonUnreadable})
		} else {
			f.meta = map[string]lifecycle.Meta{}
			for id, raw := range entries {
				var m lifecycle.Meta
				if json.Unmarshal(raw, &m) != nil {
					f.metaInvalid++
					continue
				}
				f.meta[id] = m
			}
		}
	}
	return f
}

// readFile reads path, at most maxFileBytes of it. found is false only
// when it does not exist.
func readFile(path string) (data []byte, found bool, err error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	defer file.Close()
	data, err = io.ReadAll(io.LimitReader(file, maxFileBytes+1))
	if err == nil && len(data) > maxFileBytes {
		err = fmt.Errorf("legacy: %s is larger than %d bytes", filepath.Base(path), maxFileBytes)
	}
	return data, true, err
}

// Plan is what an import does.
type Plan struct {
	// Settings are the Live settings after the import.
	Settings livecfg.Settings
	// Changed names the [live] keys the import sets, in the order the
	// earlier app's keys sort.
	Changed []string
	// Meta are the title and description overrides to add; the sessions
	// that have overrides keep theirs.
	Meta map[string]lifecycle.Meta
	// Skipped is what the import leaves out.
	Skipped []Skip
	// Browser are the prefs for the UI to keep.
	Browser BrowserPrefs

	metaInvalid int
}

// Plan maps the files over the current Live settings and the [live] table
// they were read from: a key the table sets keeps its value, repository
// folders are added to the table's, and the earlier app's defaults that
// differ from this app's are left out, browser prefs among them.
func (f Files) Plan(current livecfg.Settings, table map[string]any) Plan {
	p := Plan{Settings: current, Meta: f.meta, Skipped: slices.Clone(f.skipped), metaInvalid: f.metaInvalid}
	p.Settings.RepoRoots = slices.Clone(current.RepoRoots)
	skip := func(key, reason string) { p.Skipped = append(p.Skipped, Skip{Key: key, Reason: reason}) }
	// The earlier app ran its sessions in tmux inside its terminal app:
	// here they open as detached tmux sessions, and the terminal app is not
	// taken over.
	var useTmux bool
	if raw, ok := f.config["terminalUseTmux"]; ok {
		_ = json.Unmarshal(raw, &useTmux) // the loop reports a value that is not a bool
	}
	for _, key := range slices.Sorted(maps.Keys(f.config)) {
		raw := f.config[key]
		switch key {
		case "codeDirectories":
			var dirs []string
			if json.Unmarshal(raw, &dirs) != nil {
				skip(key, ReasonInvalid)
				continue
			}
			added, bad := false, false
			for _, dir := range dirs {
				dir = strings.TrimSpace(dir)
				switch {
				case dir == "":
				case !validFolder(dir):
					bad = true
				case !slices.Contains(p.Settings.RepoRoots, dir):
					p.Settings.RepoRoots = append(p.Settings.RepoRoots, dir)
					added = true
				}
			}
			if bad {
				skip(key, ReasonInvalid)
			}
			if added {
				p.Changed = append(p.Changed, "repo_roots")
			}
		case "terminalApp":
			var app string
			switch {
			case json.Unmarshal(raw, &app) != nil:
				skip(key, ReasonInvalid)
			case useTmux:
				skip(key, ReasonNotCarriedOver)
			case app == earlierTerminalApp && app != p.Settings.DefaultTerminal:
				skip(key, ReasonDefault)
			case !slices.Contains(livecfg.Terminals, app):
				skip(key, ReasonUnsupportedTerminal)
			default:
				setting(&p, table, key, "default_terminal", &p.Settings.DefaultTerminal, app)
			}
		case "terminalUseTmux":
			var on bool
			switch {
			case json.Unmarshal(raw, &on) != nil:
				skip(key, ReasonInvalid)
			case on == earlierTerminalUseTmux:
				skip(key, ReasonDefault)
			default:
				setting(&p, table, key, "default_terminal", &p.Settings.DefaultTerminal, "tmux")
			}
		case "createPrPrompt":
			var prompt string
			if json.Unmarshal(raw, &prompt) != nil {
				skip(key, ReasonInvalid)
				continue
			}
			prompt = strings.TrimSpace(prompt)
			probe := livecfg.Defaults()
			probe.CreatePRPrompt = prompt
			switch {
			case prompt == "":
			case prompt == earlierCreatePRPrompt:
				skip(key, ReasonDefault)
			case probe.Validate() != nil:
				skip(key, ReasonInvalid)
			default:
				setting(&p, table, key, "create_pr_prompt", &p.Settings.CreatePRPrompt, prompt)
			}
		case "askBeforeAgentResume":
			var ask bool
			switch {
			case json.Unmarshal(raw, &ask) != nil:
				skip(key, ReasonInvalid)
			case ask == earlierAskBeforeAgentResume && ask != p.Settings.AskBeforeAgentResume:
				skip(key, ReasonDefault)
			default:
				setting(&p, table, key, "ask_before_agent_resume", &p.Settings.AskBeforeAgentResume, ask)
			}
		case "notifications":
			p.Browser.Notifications = browserBool(raw, key, earlierNotifications, skip)
		case "notificationSound":
			p.Browser.NotificationSound = browserBool(raw, key, earlierNotificationSound, skip)
		case "alwaysNotify":
			p.Browser.AlwaysNotify = browserBool(raw, key, earlierAlwaysNotify, skip)
		case "showKeyboardHints":
			p.Browser.ShowKeyboardHints = browserBool(raw, key, earlierShowKeyboardHints, skip)
		case "staleThresholdMinutes":
			var minutes int
			switch {
			case json.Unmarshal(raw, &minutes) != nil || minutes < 1 || minutes > maxStaleThresholdMinutes:
				skip(key, ReasonInvalid)
			case minutes == earlierStaleThresholdMinutes:
				skip(key, ReasonDefault)
			default:
				p.Browser.StaleThresholdMinutes = &minutes
			}
		default:
			skip(key, ReasonNotCarriedOver)
		}
	}
	return p
}

// MetaSkipped adds to the plan what the import of the overrides left
// out, as the meta store counted it.
func (p *Plan) MetaSkipped(r lifecycle.MetaImport) {
	for _, s := range []struct {
		reason string
		count  int
	}{
		{ReasonAlreadySet, r.Existing},
		{ReasonInvalid, r.Invalid + p.metaInvalid},
		{ReasonFull, r.Full},
	} {
		if s.count > 0 {
			p.Skipped = append(p.Skipped, Skip{Key: MetaFile, Reason: s.reason, Count: s.count})
		}
	}
}

// browserBool is a browser pref's value, or nil when it is not a bool or
// is the earlier app's default.
func browserBool(raw jsontext.Value, key string, earlierDefault bool, skip func(key, reason string)) *bool {
	var v bool
	if json.Unmarshal(raw, &v) != nil {
		skip(key, ReasonInvalid)
		return nil
	}
	if v == earlierDefault {
		skip(key, ReasonDefault)
		return nil
	}
	return &v
}

// validFolder reports a folder the Live settings take.
func validFolder(dir string) bool {
	probe := livecfg.Defaults()
	probe.RepoRoots = []string{dir}
	return probe.Validate() == nil
}

// setting takes the earlier app's value of key for the [live] key liveKey,
// whose current value field holds, unless the [live] table sets a value of
// its own.
func setting[T comparable](p *Plan, table map[string]any, key, liveKey string, field *T, value T) {
	if *field == value {
		return
	}
	if _, own := table[liveKey]; own {
		p.Skipped = append(p.Skipped, Skip{Key: key, Reason: ReasonAlreadySet})
		return
	}
	*field = value
	p.Changed = append(p.Changed, liveKey)
}
