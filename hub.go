package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// hub is the plugin's line to HolyArrs itself: every call carries the
// plugin's own token and only the routes in access.actions answer.
type hub struct {
	base  string
	token string
	c     *http.Client

	// HolyArrs lets a plugin have 8 calls open at once, and a call waiting
	// for work is one of them. idle holds the waits for page requests to two;
	// short counts the calls turned away for want of a place, and new waits
	// hold back while there are any.
	idle  chan struct{}
	short atomic.Int32

	// eps is about the lists of episodes (see askEpisodes).
	eps struct {
		sync.Mutex
		wait  time.Duration
		until time.Time
	}
}

// How long things may take with HolyArrs; variables so the tests needn't wait.
var (
	busyTime = 30 * time.Second // trying again while HolyArrs has no place for a call
	readTime = 30 * time.Second // reading one title's details
	restTime = 5 * time.Minute  // leaving the lists of episodes alone after one hung
)

func newHub(base, token string) *hub {
	return &hub{
		base:  strings.TrimRight(base, "/"),
		token: token,
		// Long-polls wait for work, so the timeout is well past HolyArrs' own wait.
		c:    &http.Client{Timeout: 120 * time.Second},
		idle: make(chan struct{}, 2),
	}
}

var errNoWork = errors.New("no work")

// call is once, tried again for a while when HolyArrs has no place for it.
func (h *hub) call(ctx context.Context, method, path string, body, out any) error {
	err := h.once(ctx, method, path, body, out)
	if hubStatus(err) != http.StatusTooManyRequests {
		return err
	}
	h.short.Add(1)
	defer h.short.Add(-1)
	wait, end := 250*time.Millisecond, time.Now().Add(busyTime)
	for hubStatus(err) == http.StatusTooManyRequests && time.Now().Add(wait).Before(end) {
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
		wait = min(wait*2, 4*time.Second)
		err = h.once(ctx, method, path, body, out)
	}
	return err
}

// once sends one request. body, when not nil, is sent as JSON; out, when not
// nil, receives the decoded answer.
func (h *hub) once(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, h.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := h.c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode == http.StatusNoContent {
		// On a work queue this means "nothing yet"; anywhere else it is a plain yes.
		if method == http.MethodGet {
			return errNoWork
		}
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &hubError{status: resp.StatusCode, msg: fmt.Sprintf("%s %s: %d %s", method, path, resp.StatusCode, clip(string(raw), 300))}
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// hubError is HolyArrs saying no, with the status it answered.
type hubError struct {
	status int
	msg    string
}

func (e *hubError) Error() string { return e.msg }

// hubStatus is the status HolyArrs refused a call with, or 0 for any other failure.
func hubStatus(err error) int {
	var he *hubError
	if errors.As(err, &he) {
		return he.status
	}
	return 0
}

// noAnswer says whether a call failed in a way that says nothing about what
// was asked: HolyArrs could not be reached, took too long or was too busy. A
// plain no (such as "no such title") is an answer.
func noAnswer(err error) bool {
	if err == nil {
		return false
	}
	st := hubStatus(err)
	return st == 0 || st == http.StatusRequestTimeout || st == http.StatusTooManyRequests || st >= 500
}

var errResting = errors.New("HolyArrs did not answer for the last show's episodes, so it is not asked for now")

// askEpisodes runs ask, which reads a show's episodes. HolyArrs looks at the
// files for that, and when their folder is on a computer that can't be reached
// it hangs, and goes on holding the call's place after the plugin has given
// up. A few of those leave no place for anything else, so after one the lists
// are left alone for a while, longer each time.
func (h *hub) askEpisodes(ctx context.Context, ask func(context.Context) error) error {
	h.eps.Lock()
	resting := time.Now().Before(h.eps.until)
	h.eps.Unlock()
	if resting {
		return errResting
	}
	c, cancel := context.WithTimeout(ctx, readTime)
	defer cancel()
	err := ask(c)
	h.eps.Lock()
	defer h.eps.Unlock()
	switch {
	case err == nil:
		h.eps.wait = 0
	case errors.Is(c.Err(), context.DeadlineExceeded) && hubStatus(err) == 0:
		h.eps.wait = min(max(h.eps.wait*2, restTime), 6*restTime)
		h.eps.until = time.Now().Add(h.eps.wait)
	}
	return err
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// title is the part of a HolyArrs title this plugin uses.
type title struct {
	ID   int64  `json:"id"`
	Kind string `json:"kind"` // movie or show
	Name string `json:"name"`
	Year int    `json:"year,omitempty"`
	TMDB int64  `json:"tmdb,omitempty"`
	IMDb string `json:"-"`
}

// titles reads the whole library. HolyArrs answers with a list, or with an
// object holding one; both are read.
func (h *hub) titles(ctx context.Context) ([]title, error) {
	var raw json.RawMessage
	if err := h.call(ctx, http.MethodGet, "/api/v1/titles", nil, &raw); err != nil {
		return nil, err
	}
	var rows []map[string]any
	if json.Unmarshal(raw, &rows) != nil {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, errors.New("could not read the title list")
		}
		for _, k := range []string{"titles", "items", "results", "data"} {
			if v, ok := obj[k]; ok && json.Unmarshal(v, &rows) == nil {
				break
			}
		}
	}
	out := make([]title, 0, len(rows))
	for _, r := range rows {
		t := title{ID: num(r["id"]), Kind: str(r["kind"]), Name: str(r["name"]), Year: int(num(r["year"]))}
		if t.Name == "" {
			t.Name = str(r["title"])
		}
		t.TMDB, t.IMDb = tmdbOf(r), imdbOf(r)
		if t.ID > 0 {
			out = append(out, t)
		}
	}
	return out, nil
}

// one reads a single title.
func (h *hub) one(ctx context.Context, id int64) (title, error) {
	var r map[string]any
	if err := h.call(ctx, http.MethodGet, "/api/v1/titles/"+strconv.FormatInt(id, 10), nil, &r); err != nil {
		return title{}, err
	}
	if inner, ok := r["title"].(map[string]any); ok {
		r = inner
	}
	t := title{ID: num(r["id"]), Kind: str(r["kind"]), Name: str(r["name"]), Year: int(num(r["year"])), TMDB: tmdbOf(r), IMDb: imdbOf(r)}
	if t.ID == 0 {
		return title{}, errors.New("no such title")
	}
	return t, nil
}

// tmdbOf finds a title's TMDB id wherever HolyArrs keeps it.
func tmdbOf(r map[string]any) int64 {
	if ids, ok := r["ids"].(map[string]any); ok {
		for _, k := range []string{"tmdb", "tmdb_id", "TMDB"} {
			if n := num(ids[k]); n > 0 {
				return n
			}
		}
	}
	return num(r["tmdb_id"])
}

func imdbOf(r map[string]any) string {
	if ids, ok := r["ids"].(map[string]any); ok {
		if s, ok := ids["imdb"].(string); ok && strings.HasPrefix(s, "tt") {
			return s
		}
	}
	return ""
}

func num(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// setArtwork saves a picture as a title's poster or backdrop.
func (h *hub) setArtwork(ctx context.Context, titleID int64, kind string, pic []byte) error {
	return h.call(ctx, http.MethodPost, "/api/v1/plugin-hooks/artwork", map[string]any{
		"title_id": titleID,
		"kind":     kind,
		"image":    base64.StdEncoding.EncodeToString(pic),
	}, nil)
}

// hubArtName is the name HolyArrs files a picture under: the first half of
// its SHA-256, in hex, as its artwork folder shows.
func hubArtName(pic []byte) string {
	sum := sha256.Sum256(pic)
	return hex.EncodeToString(sum[:16])
}

var artNameRE = regexp.MustCompile(`\b[0-9a-f]{32}\b`)

// artNames lists the picture names a title's details mention.
func artNames(raw any) []string {
	b, _ := json.Marshal(raw)
	return artNameRE.FindAllString(string(b), -1)
}

// posterNames reads a title's details afresh for the picture names in them.
func (h *hub) posterNames(ctx context.Context, titleID int64) ([]string, error) {
	var raw any
	if err := h.call(ctx, http.MethodGet, "/api/v1/titles/"+strconv.FormatInt(titleID, 10), nil, &raw); err != nil {
		return nil, err
	}
	return artNames(raw), nil
}

// job is one piece of work HolyArrs hands the plugin on a hook.
type job struct {
	ID      string          `json:"id"`
	Op      string          `json:"op"`
	Payload json.RawMessage `json:"payload"`
}

// nextJob waits for the next piece of work on a hook.
func (h *hub) nextJob(ctx context.Context, hook string) (job, error) {
	var j job
	if hook == "pages" {
		select {
		case h.idle <- struct{}{}:
			defer func() { <-h.idle }()
		case <-ctx.Done():
			return j, ctx.Err()
		}
	}
	// A call that found no place goes first, but the page is not kept waiting long.
	for end := time.Now().Add(5 * time.Second); h.short.Load() > 0 && time.Now().Before(end); {
		select {
		case <-ctx.Done():
			return j, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	err := h.once(ctx, http.MethodGet, "/api/v1/plugin-hooks/"+hook, nil, &j)
	return j, err
}

func (h *hub) answer(ctx context.Context, hook, id string, data any, fail string) error {
	body := map[string]any{"job": id}
	if fail != "" {
		body["error"] = fail
	} else {
		body["data"] = data
	}
	return h.call(ctx, http.MethodPost, "/api/v1/plugin-hooks/"+hook, body, nil)
}
