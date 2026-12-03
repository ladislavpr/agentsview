// Package pty runs built-in terminals: commands in ptys the server owns, so
// the app shows them in its own window instead of a terminal app's.
//
// A Host starts each command in the user's interactive login shell, as a
// terminal app would, keeps the newest output for clients that attach
// later, and passes their input and size on. Output carries byte offsets: an
// attaching client gets the kept output from the offset it asks for, then
// every later batch, with no gap and no overlap between the two. A terminal
// that ended stays readable for a while (EndedTTL), marked as ended, then
// goes.
//
// Built-in terminals need Unix ptys; on Windows, Open reports
// ErrUnsupported.
package pty

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const (
	// DefaultMaxBuffer is how much output a terminal keeps for replay.
	DefaultMaxBuffer = 1 << 20
	// DefaultFlushInterval is how long output gathers before it goes to
	// attached clients.
	DefaultFlushInterval = 16 * time.Millisecond
	// DefaultEndedTTL is how long an ended terminal stays readable.
	DefaultEndedTTL = 10 * time.Minute

	defaultCols, defaultRows = 120, 32
	// maxPending flushes output early when this much has gathered.
	maxPending     = 64 << 10
	readBufferSize = 32 << 10
	// drainGrace is how long the output of an exited shell may take to
	// arrive. A process the shell left behind can keep the pty open; the
	// terminal ends anyway.
	drainGrace = 500 * time.Millisecond
	// killAfter is how long a closed terminal's processes have to exit
	// after the hangup before they are killed.
	killAfter = 5 * time.Second
	// writeTimeout bounds a write to a terminal whose program reads no
	// input.
	writeTimeout = 5 * time.Second
	// subscriberBuffer is how many events an attached client may fall
	// behind before it is dropped.
	subscriberBuffer = 64
)

var (
	// ErrUnsupported reports a platform without Unix ptys.
	ErrUnsupported = errors.New("built-in terminals are not supported on this platform")
	// ErrNotFound reports an ID no terminal has (any more).
	ErrNotFound = errors.New("no built-in terminal has this ID")
	// ErrEnded reports a terminal whose command has exited.
	ErrEnded = errors.New("the terminal has ended")
	// ErrShuttingDown reports a host that no longer opens terminals.
	ErrShuttingDown = errors.New("the server is shutting down")
	// ErrNoCommand reports an empty command.
	ErrNoCommand = errors.New("no command to run")
	// ErrBadFolder reports a folder that is not an absolute path to an
	// existing directory.
	ErrBadFolder = errors.New("the folder must be an absolute path to an existing directory")
)

// Config configures a Host.
type Config struct {
	// Shell is the user's login shell; $SHELL from Env, else /bin/sh, when
	// empty.
	Shell string
	// Env is the environment terminals start from; os.Environ() when nil.
	// What would mislead a terminal is removed (see terminalEnv).
	Env []string
	// MaxBuffer is the output kept per terminal; DefaultMaxBuffer when
	// zero.
	MaxBuffer int
	// FlushInterval batches output; DefaultFlushInterval when zero.
	FlushInterval time.Duration
	// EndedTTL is how long an ended terminal stays; DefaultEndedTTL when
	// zero.
	EndedTTL time.Duration
	// BeginWork, when set, is called for each terminal that starts and its
	// result called when the terminal's command exits, so a server that
	// exits when idle keeps running while a terminal does
	// (server.IdleTracker.BeginWork). A false ok refuses the terminal: the
	// server is shutting down.
	BeginWork func() (end func(), ok bool)
}

// Info describes a terminal.
type Info struct {
	ID        string    `json:"id" doc:"Built-in terminal ID"`
	PID       int       `json:"pid" doc:"Process ID of the terminal's shell"`
	TTY       string    `json:"tty" doc:"Device path of the terminal's pty"`
	Cwd       string    `json:"cwd" doc:"Folder the command started in"`
	Title     string    `json:"title" doc:"Title for the terminal's tab"`
	StartedAt time.Time `json:"started_at"`
	Exited    bool      `json:"exited" doc:"The command has exited; the terminal shows its last output only"`
	ExitCode  int       `json:"exit_code" doc:"Exit code once exited; -1 when a signal ended it"`
	End       int64     `json:"end" doc:"Offset just after the newest output byte"`
}

// OpenRequest is a terminal to open.
type OpenRequest struct {
	// Command is run by the user's shell (`$SHELL -l -i -c Command`). The
	// caller builds it; it never comes from a client.
	Command string
	// Cwd is the folder to start in: an absolute path to a directory.
	Cwd string
	// Title names the terminal's tab.
	Title string
}

// EventKind tells what an Event carries.
type EventKind int

const (
	// EventOutput carries output.
	EventOutput EventKind = iota
	// EventExit reports that the command exited.
	EventExit
	// EventClosed reports that the terminal was closed or forgotten; no
	// event follows.
	EventClosed
)

// Event is what an attached client receives.
type Event struct {
	Kind EventKind
	// Output and Start: the batch and the offset of its first byte.
	Output []byte
	Start  int64
	// ExitCode for EventExit.
	ExitCode int
}

// Attachment is a client's view of a terminal: the kept output from the
// offset it asked for, then every later event on Events.
type Attachment struct {
	// Info is the terminal as it was when the client attached. An ended
	// terminal's Info says so before its output replays.
	Info Info
	// Replay is the kept output from Start on, up to Info.End.
	Replay []byte
	// Start is the offset of Replay's first byte: the asked offset, or the
	// oldest kept byte when older output is gone.
	Start int64
	// Events delivers the output after Info.End, the exit and the close,
	// in order. It closes after EventClosed, on Detach, or without
	// EventClosed when the client fell too far behind: it may attach again
	// from the offset it reached.
	Events <-chan Event

	detach func()
}

// Detach stops the events and closes Events.
func (a *Attachment) Detach() { a.detach() }

// process is a command running in a pty.
type process interface {
	Read(b []byte) (int, error)
	Write(b []byte, deadline time.Time) (int, error)
	TTY() string
	PID() int
	Resize(cols, rows int) error
	// Hangup ends the command as closing its window would.
	Hangup()
	// Kill ends what the hangup left.
	Kill()
	// CloseMaster closes the pty, ending a Read in flight.
	CloseMaster()
	// Wait returns the exit code once the shell exits.
	Wait() int
}

type startFunc func(ctx context.Context, argv []string, dir string, env []string, cols, rows int) (process, error)

// Host runs built-in terminals. It is safe for concurrent use.
type Host struct {
	cfg   Config
	start startFunc

	mu       sync.Mutex
	terms    map[string]*terminal
	shutdown bool
	wg       sync.WaitGroup
}

type terminal struct {
	info Info
	proc process
	ring *ring

	pending    []byte
	flushTimer *time.Timer
	exited     bool
	exitCode   int
	// gone marks a terminal removed from the host: closed or forgotten.
	gone   bool
	forget *time.Timer
	subs   map[*subscriber]struct{}

	writeMu  sync.Mutex
	readDone chan struct{}
	// done closes once the shell has exited and its output is in.
	done chan struct{}
}

type subscriber struct {
	ch chan Event
}

// New returns a Host.
func New(cfg Config) *Host {
	if cfg.Env == nil {
		cfg.Env = os.Environ()
	}
	if cfg.Shell == "" {
		cfg.Shell = envValue(cfg.Env, "SHELL")
	}
	if cfg.Shell == "" {
		cfg.Shell = "/bin/sh"
	}
	if cfg.MaxBuffer <= 0 {
		cfg.MaxBuffer = DefaultMaxBuffer
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = DefaultFlushInterval
	}
	if cfg.EndedTTL <= 0 {
		cfg.EndedTTL = DefaultEndedTTL
	}
	return &Host{cfg: cfg, start: startProcess, terms: map[string]*terminal{}}
}

func envValue(env []string, name string) string {
	for _, kv := range slices.Backward(env) {
		if len(kv) > len(name) && kv[len(name)] == '=' && kv[:len(name)] == name {
			return kv[len(name)+1:]
		}
	}
	return ""
}

// Open starts a terminal running req.Command in the user's interactive
// login shell, so their aliases and PATH apply as in a terminal app. The
// terminal ends when the command does.
func (h *Host) Open(ctx context.Context, req OpenRequest) (Info, error) {
	if req.Command == "" {
		return Info{}, ErrNoCommand
	}
	if !filepath.IsAbs(req.Cwd) {
		return Info{}, ErrBadFolder
	}
	if st, err := os.Stat(req.Cwd); err != nil || !st.IsDir() {
		return Info{}, ErrBadFolder
	}
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.shutdown {
		return Info{}, ErrShuttingDown
	}
	endWork := func() {}
	if h.cfg.BeginWork != nil {
		end, ok := h.cfg.BeginWork()
		if !ok {
			return Info{}, ErrShuttingDown
		}
		endWork = end
	}
	argv := []string{h.cfg.Shell, "-l", "-i", "-c", req.Command}
	// The terminal outlives the request that opens it: Close and Shutdown
	// end it, not the request's cancellation.
	proc, err := h.start(context.WithoutCancel(ctx), argv, req.Cwd, terminalEnv(h.cfg.Env), defaultCols, defaultRows)
	if err != nil {
		endWork()
		return Info{}, err
	}
	t := &terminal{
		info: Info{
			ID:        rand.Text(),
			PID:       proc.PID(),
			TTY:       proc.TTY(),
			Cwd:       req.Cwd,
			Title:     req.Title,
			StartedAt: time.Now().UTC(),
		},
		proc:     proc,
		ring:     newRing(h.cfg.MaxBuffer),
		subs:     map[*subscriber]struct{}{},
		readDone: make(chan struct{}),
		done:     make(chan struct{}),
	}
	h.terms[t.info.ID] = t
	h.wg.Add(2)
	go h.read(t)
	go h.wait(t, endWork)
	return h.infoLocked(t), nil
}

// read passes the terminal's output on until the pty closes.
func (h *Host) read(t *terminal) {
	defer h.wg.Done()
	defer close(t.readDone)
	buf := make([]byte, readBufferSize)
	for {
		n, err := t.proc.Read(buf)
		if n > 0 {
			h.mu.Lock()
			h.outputLocked(t, buf[:n])
			h.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// wait reports the exit once the shell exits and its output is in.
func (h *Host) wait(t *terminal, endWork func()) {
	defer h.wg.Done()
	code := t.proc.Wait()
	select {
	case <-t.readDone:
	case <-time.After(drainGrace):
		t.proc.CloseMaster()
		<-t.readDone
	}
	t.proc.CloseMaster()

	h.mu.Lock()
	h.flushLocked(t)
	t.exited, t.exitCode = true, code
	if !t.gone {
		h.publishLocked(t, Event{Kind: EventExit, ExitCode: code})
		t.forget = time.AfterFunc(h.cfg.EndedTTL, func() { h.forgetTerminal(t) })
	}
	h.mu.Unlock()
	close(t.done)
	endWork()
}

func (h *Host) outputLocked(t *terminal, p []byte) {
	if t.gone {
		return
	}
	t.pending = append(t.pending, p...)
	if len(t.pending) >= maxPending {
		h.flushLocked(t)
		return
	}
	if t.flushTimer == nil {
		t.flushTimer = time.AfterFunc(h.cfg.FlushInterval, func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.flushLocked(t)
		})
	}
}

// flushLocked moves the gathered output into the kept output and sends it
// to attached clients.
func (h *Host) flushLocked(t *terminal) {
	if t.flushTimer != nil {
		t.flushTimer.Stop()
		t.flushTimer = nil
	}
	if len(t.pending) == 0 || t.gone {
		return
	}
	data := t.pending
	t.pending = nil
	start := t.ring.end
	t.ring.write(data)
	h.publishLocked(t, Event{Kind: EventOutput, Output: data, Start: start})
}

// publishLocked hands ev to every attached client; one whose buffer is full
// is dropped.
func (h *Host) publishLocked(t *terminal, ev Event) {
	for sub := range t.subs {
		select {
		case sub.ch <- ev:
		default:
			delete(t.subs, sub)
			close(sub.ch)
		}
	}
}

// removeLocked takes a terminal off the host and tells its clients.
func (h *Host) removeLocked(t *terminal) {
	delete(h.terms, t.info.ID)
	t.gone = true
	if t.flushTimer != nil {
		t.flushTimer.Stop()
		t.flushTimer = nil
	}
	if t.forget != nil {
		t.forget.Stop()
	}
	for sub := range t.subs {
		select {
		case sub.ch <- Event{Kind: EventClosed}:
		default:
		}
		close(sub.ch)
	}
	clear(t.subs)
}

func (h *Host) forgetTerminal(t *terminal) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.terms[t.info.ID] == t {
		h.removeLocked(t)
	}
}

func (h *Host) infoLocked(t *terminal) Info {
	info := t.info
	info.Exited, info.ExitCode = t.exited, t.exitCode
	info.End = t.ring.end
	return info
}

// Write types data into a running terminal.
func (h *Host) Write(ctx context.Context, id string, data []byte) error {
	h.mu.Lock()
	t, err := h.runningLocked(id)
	h.mu.Unlock()
	if err != nil {
		return err
	}
	deadline := time.Now().Add(writeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if _, err := t.proc.Write(data, deadline); err != nil {
		if errors.Is(err, os.ErrClosed) {
			return ErrEnded
		}
		return err
	}
	return nil
}

// Resize sets a running terminal's size, clamped to 2-500 columns and
// 1-200 rows.
func (h *Host) Resize(id string, cols, rows int) error {
	h.mu.Lock()
	t, err := h.runningLocked(id)
	h.mu.Unlock()
	if err != nil {
		return err
	}
	return t.proc.Resize(min(max(cols, 2), 500), min(max(rows, 1), 200))
}

func (h *Host) runningLocked(id string) (*terminal, error) {
	t, ok := h.terms[id]
	if !ok {
		return nil, ErrNotFound
	}
	if t.exited {
		return nil, ErrEnded
	}
	return t, nil
}

// Attach returns the terminal's output from offset from on and subscribes
// to what follows. Pending output is sent first, so the replay and the
// events meet exactly.
func (h *Host) Attach(id string, from int64) (*Attachment, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t, ok := h.terms[id]
	if !ok {
		return nil, ErrNotFound
	}
	h.flushLocked(t)
	replay, start := t.ring.from(from)
	sub := &subscriber{ch: make(chan Event, subscriberBuffer)}
	t.subs[sub] = struct{}{}
	return &Attachment{
		Info:   h.infoLocked(t),
		Replay: replay,
		Start:  start,
		Events: sub.ch,
		detach: func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			if _, ok := t.subs[sub]; ok {
				delete(t.subs, sub)
				close(sub.ch)
			}
		},
	}, nil
}

// Close ends a terminal, if it still runs, and forgets it. It reports
// whether the terminal existed.
func (h *Host) Close(id string) bool {
	h.mu.Lock()
	t, ok := h.terms[id]
	if !ok {
		h.mu.Unlock()
		return false
	}
	h.removeLocked(t)
	running := !t.exited
	if running {
		h.wg.Add(1)
	}
	h.mu.Unlock()
	if running {
		h.hangup(t)
	}
	return true
}

// hangup ends a running terminal, killing what the hangup leaves after
// killAfter. The caller added one to h.wg.
func (h *Host) hangup(t *terminal) {
	t.proc.Hangup()
	go func() {
		defer h.wg.Done()
		select {
		case <-t.done:
		case <-time.After(killAfter):
			t.proc.Kill()
		}
	}()
}

// Shutdown closes every terminal and waits for their processes to exit,
// or for ctx to end, when it kills what remains. The host opens no
// terminal afterwards.
func (h *Host) Shutdown(ctx context.Context) error {
	h.mu.Lock()
	h.shutdown = true
	var running []*terminal
	for _, t := range h.terms {
		h.removeLocked(t)
		if !t.exited {
			running = append(running, t)
			h.wg.Add(1)
		}
	}
	h.mu.Unlock()
	if len(running) == 0 {
		return nil
	}
	for _, t := range running {
		h.hangup(t)
	}
	done := make(chan struct{})
	go func() {
		h.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		for _, t := range running {
			t.proc.Kill()
		}
		return ctx.Err()
	}
}

// Get returns a terminal's info.
func (h *Host) Get(id string) (Info, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t, ok := h.terms[id]
	if !ok {
		return Info{}, false
	}
	return h.infoLocked(t), true
}

// List returns every terminal, running or ended, oldest first.
func (h *Host) List() []Info {
	h.mu.Lock()
	defer h.mu.Unlock()
	infos := make([]Info, 0, len(h.terms))
	for _, t := range h.terms {
		infos = append(infos, h.infoLocked(t))
	}
	slices.SortFunc(infos, func(a, b Info) int {
		if c := a.StartedAt.Compare(b.StartedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return infos
}

// TerminalByTTY returns the ID of the running terminal on tty. An ended
// terminal's tty may belong to another program by now.
func (h *Host) TerminalByTTY(tty string) (string, bool) {
	if tty == "" {
		return "", false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, t := range h.terms {
		if !t.exited && t.info.TTY == tty {
			return t.info.ID, true
		}
	}
	return "", false
}

// IsRunning reports whether the terminal exists and its command runs.
func (h *Host) IsRunning(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	t, ok := h.terms[id]
	return ok && !t.exited
}
