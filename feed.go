package main

import (
	"regexp"
	"strings"
	"sync"
	"time"
)

// feed keeps the plugin's most recent log lines in memory, so the Automatic
// page can show what is going on without opening HolyArrs' logs.
type feed struct {
	mu    sync.Mutex
	lines []feedLine
}

type feedLine struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

const feedKeep = 200

// activity is where log output goes as well as to HolyArrs' log.
var activity = &feed{}

// Some sources take their key in the address, and an error can repeat that
// address; the page never shows the key.
var feedSecret = regexp.MustCompile(`(?i)((?:api_?key|token)=)[^&\s"']+`)

func (f *feed) Write(p []byte) (int, error) {
	now := time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			f.lines = append(f.lines, feedLine{At: now, Text: feedSecret.ReplaceAllString(l, "${1}…")})
		}
	}
	if over := len(f.lines) - feedKeep; over > 0 {
		f.lines = append(f.lines[:0:0], f.lines[over:]...)
	}
	return len(p), nil
}

// recent gives up to n lines, newest first.
func (f *feed) recent(n int) []feedLine {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]feedLine, 0, min(n, len(f.lines)))
	for i := len(f.lines) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, f.lines[i])
	}
	return out
}
