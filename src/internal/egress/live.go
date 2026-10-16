package egress

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"sync"
	"time"
)

// Checker decides about one destination. *Policy and *LivePolicy are Checkers.
type Checker interface {
	Check(host string, port int, connect bool) Decision
}

// LivePolicy is the allow list of a settings file, re-read when the file
// changes, plus allow rules added while a sandbox runs (isolagent allow),
// which only live in memory. Deny rules in the file win over those too.
type LivePolicy struct {
	path string
	load func(path string) ([]string, error) // reads the file's allow list (config.AllowRules)
	log  func(string)                        // reports reloads and kept rules, for the egress log

	mu    sync.Mutex
	cur   *Policy
	mod   time.Time
	size  int64
	extra []string
}

// NewLivePolicy loads the allow list of the settings file at path with load.
// A missing file means deny all until it appears; a broken one is an error.
func NewLivePolicy(path string, load func(string) ([]string, error), log func(string)) (*LivePolicy, error) {
	lp := &LivePolicy{path: path, load: load, log: log, cur: &Policy{Source: path}}
	if err := lp.reload(true); err != nil {
		return nil, err
	}
	return lp, nil
}

// Check re-reads the file first if it changed since the last read.
func (lp *LivePolicy) Check(host string, port int, connect bool) Decision {
	lp.mu.Lock()
	defer lp.mu.Unlock()
	lp.reload(false)
	return lp.cur.check(host, port, connect, lp.extra)
}

// Allow adds an allow rule (example.com or .example.com) for as long as this
// gate lives.
func (lp *LivePolicy) Allow(rule string) (string, error) {
	r, err := parseRule(rule)
	if err != nil {
		return "", err
	}
	lp.mu.Lock()
	defer lp.mu.Unlock()
	lp.extra = append(lp.extra, r)
	return r, nil
}

// reload re-reads the file if its modification time or size changed. A
// broken edit keeps the previous rules (a typo mustn't cut off a running
// sandbox) and says so; a deleted file means deny all. At start (first), a
// broken file is an error instead. The caller holds mu, except at start.
func (lp *LivePolicy) reload(first bool) error {
	fi, err := os.Stat(lp.path) // #nosec G703 -- the user's own policy file, read-only stat
	if errors.Is(err, fs.ErrNotExist) {
		if !first && (len(lp.cur.rules) > 0 || len(lp.cur.denies) > 0) {
			lp.note(lp.path + " is gone: everything is denied until it's back")
		}
		lp.cur, lp.mod, lp.size = &Policy{Source: lp.path}, time.Time{}, 0
		return nil
	}
	if err != nil {
		return err
	}
	if !first && fi.ModTime().Equal(lp.mod) && fi.Size() == lp.size {
		return nil
	}
	rules, err := lp.load(lp.path)
	var p *Policy
	if err == nil {
		p, err = NewPolicy(rules, lp.path)
	}
	if err != nil {
		if first {
			return err
		}
		lp.note("kept the previous rules: " + strings.ReplaceAll(err.Error(), "\n", " "))
		lp.mod, lp.size = fi.ModTime(), fi.Size() // don't repeat the message on every request
		return nil
	}
	if !first {
		lp.note("reloaded " + lp.path)
	}
	lp.cur, lp.mod, lp.size = p, fi.ModTime(), fi.Size()
	return nil
}

func (lp *LivePolicy) note(msg string) {
	if lp.log != nil {
		lp.log(msg)
	}
}
