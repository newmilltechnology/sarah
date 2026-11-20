package backup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Result is the outcome of one run. File is a name, never a path to data.
type Result struct {
	At   time.Time
	File string
	OK   bool
}

// Status is what an admin sees: no key, no connection string.
type Status struct {
	Dir       string
	IsDefault bool
	Last      *Result
	Copies    []string
}

// Manager runs copies into the folder the clinic chose (kept in a small
// settings file) and remembers the last result. It is safe for concurrent
// use; one copy runs at a time.
type Manager struct {
	base       Config
	settings   string
	defaultDir string

	run  sync.Mutex
	mu   sync.Mutex
	last *Result
}

// NewManager returns a Manager. base holds the tools, connection and key;
// its Dir is ignored. settings is the settings file; defaultDir is used
// until the clinic chooses another folder.
func NewManager(base Config, settings, defaultDir string) (*Manager, error) {
	base.Dir = defaultDir
	if err := base.check(); err != nil || settings == "" {
		return nil, ErrConfig
	}
	return &Manager{base: base, settings: settings, defaultDir: defaultDir}, nil
}

type settingsFile struct {
	Dir string `json:"dir"`
}

// Dir is the folder copies go to now.
func (m *Manager) Dir() string {
	b, err := os.ReadFile(m.settings)
	if err != nil {
		return m.defaultDir
	}
	var s settingsFile
	if json.Unmarshal(b, &s) != nil || s.Dir == "" {
		return m.defaultDir
	}
	return s.Dir
}

// ErrBadFolder is returned for a folder that is not absolute or cannot be
// written.
var ErrBadFolder = errors.New("backup: the folder is not an absolute path that can be written")

// SetDir chooses the folder, after proving it can be written.
func (m *Manager) SetDir(dir string) error {
	dir = filepath.Clean(dir)
	if !filepath.IsAbs(dir) {
		return ErrBadFolder
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ErrBadFolder
	}
	probe := filepath.Join(dir, ".bedstone-write-test")
	if err := os.WriteFile(probe, []byte("x"), 0o600); err != nil {
		return ErrBadFolder
	}
	_ = os.Remove(probe)
	b, _ := json.Marshal(settingsFile{Dir: dir})
	if err := os.WriteFile(m.settings, b, 0o600); err != nil {
		return errors.New("backup: save the folder")
	}
	return nil
}

// RunNow makes one copy now.
func (m *Manager) RunNow(ctx context.Context, now time.Time) (Result, error) {
	m.run.Lock()
	defer m.run.Unlock()
	cfg := m.base
	cfg.Dir = m.Dir()
	path, err := Run(ctx, cfg, now)
	r := Result{At: now.UTC(), OK: err == nil}
	if path != "" {
		r.File = filepath.Base(path)
	}
	m.mu.Lock()
	m.last = &r
	m.mu.Unlock()
	return r, err
}

// Status reports the folder, the last run and the copies there.
func (m *Manager) Status() Status {
	dir := m.Dir()
	s := Status{Dir: dir, IsDefault: filepath.Clean(dir) == filepath.Clean(m.defaultDir)}
	m.mu.Lock()
	if m.last != nil {
		l := *m.last
		s.Last = &l
	}
	m.mu.Unlock()
	if list, err := List(dir); err == nil {
		for _, n := range list {
			s.Copies = append(s.Copies, Describe(n))
		}
	}
	return s
}

// Nightly runs a copy at hour:00 in loc every day until ctx ends, calling
// done with each result.
func (m *Manager) Nightly(ctx context.Context, hour int, loc *time.Location, clock func() time.Time, done func(Result, error)) {
	for {
		wait := time.Until(NextRun(clock(), hour, loc))
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
			r, err := m.RunNow(ctx, clock())
			if done != nil {
				done(r, err)
			}
		}
	}
}
