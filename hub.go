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
	"time"
)

// hub is the plugin's line to HolyArrs itself: every call carries the
// plugin's own token and only the routes in access.actions answer.
type hub struct {
	base  string
	token string
	c     *http.Client
}

func newHub(base, token string) *hub {
	return &hub{
		base:  strings.TrimRight(base, "/"),
		token: token,
		// Long-polls wait for work, so the timeout is well past HolyArrs' own wait.
		c: &http.Client{Timeout: 120 * time.Second},
	}
}

var errNoWork = errors.New("no work")

// call sends one request. body, when not nil, is sent as JSON; out, when not
// nil, receives the decoded answer.
func (h *hub) call(ctx context.Context, method, path string, body, out any) error {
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

func (h *hub) nextJob(ctx context.Context, hook string) (job, error) {
	var j job
	err := h.call(ctx, http.MethodGet, "/api/v1/plugin-hooks/"+hook, nil, &j)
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
