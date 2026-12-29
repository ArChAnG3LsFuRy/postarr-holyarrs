package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// plex sends finished artwork to a Plex server. HolyArrs keeps its own
// pictures and does not pass them on, and a plugin can't use HolyArrs' own
// Plex sign-in, so the owner gives this plugin the server's address and a token.
type plex struct {
	base  string
	token string
	bad   string // why the address can't work, in words; empty when it can
	c     *http.Client

	mu      sync.Mutex
	index   map[string]string   // "movie:tmdb:123" or "show:imdb:tt1" -> ratingKey (the first copy)
	copies  map[string][]string // the same -> every copy of the title, in library order
	back    map[string]int64    // a movie's ratingKey -> its TMDB id
	marks   map[string]string   // a movie's or show's ratingKey -> the address of the poster Plex shows
	secs    []string            // the movie and show libraries
	libs    map[string]string   // an item's ratingKey -> the name of the library it is in
	colls   []collection        // the collections, kept for a few minutes
	collAt  time.Time
	read    time.Time
	status  string // the last problem, in words; empty when all is well
	reading bool   // a new list is being read behind the scenes
	gone    bool   // the last call found no way to Plex, however often it tried
}

func newPlex(base, token string) *plex {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base != "" && !strings.Contains(base, "://") {
		base = "http://" + base
	}
	p := &plex{base: base, token: strings.TrimSpace(token), c: &http.Client{Timeout: 60 * time.Second}}
	// HolyArrs lets a plugin reach names only, never an address written as numbers.
	if u, err := url.Parse(base); err == nil && net.ParseIP(u.Hostname()) != nil {
		p.bad = "the Plex address is written as numbers (" + u.Hostname() + "), and HolyArrs only lets a plugin reach a name. Use the server's name instead, like http://plex:32400 (or http://host.docker.internal:32400 when Plex runs on the same computer outside Docker), then " + allowHint("", "plex:32400")
	}
	return p
}

func (p *plex) on() bool { return p != nil && p.base != "" && p.token != "" }

// plexWaits is how long a call waits before each new try when there was no way
// to Plex: it can be out of reach for some seconds while it is busy. (A
// variable, so a test need not wait as long.)
var plexWaits = []time.Duration{2 * time.Second, 5 * time.Second}

// plexAway is the error for a call that never got to Plex, so that making it
// again is safe whatever it was.
type plexAway struct{ error }

// do makes a call to Plex, and makes it again when there was no way to Plex.
// While Plex stays away, only the first call waits for it like that; the ones
// after it are made once, until one gets through.
func (p *plex) do(ctx context.Context, method, path string, body []byte, ctype string, out any) error {
	if p.bad != "" {
		return errors.New(p.bad)
	}
	var away plexAway
	err := p.once(ctx, method, path, body, ctype, out)
	p.mu.Lock()
	gone := p.gone
	p.mu.Unlock()
	if !gone {
		for _, wait := range plexWaits {
			if !errors.As(err, &away) {
				break
			}
			if end, ok := ctx.Deadline(); ok && time.Until(end) <= wait {
				return err // no time left for it, which says nothing about Plex
			}
			select {
			case <-ctx.Done():
				return err
			case <-time.After(wait):
			}
			err = p.once(ctx, method, path, body, ctype, out)
		}
	}
	p.mu.Lock()
	p.gone = errors.As(err, &away)
	p.mu.Unlock()
	return err
}

// noWay says whether a refusal is HolyArrs' own, given when it could not
// connect to the server or the owner has not allowed it. It is a bare 403,
// without the date and the other headers a server puts on its answers.
func noWay(resp *http.Response) bool {
	return resp.StatusCode == http.StatusForbidden && resp.ContentLength == 0 &&
		resp.Header.Get("Date") == "" && resp.Header.Get("X-Plex-Protocol") == ""
}

func (p *plex) once(ctx context.Context, method, path string, body []byte, ctype string, out any) error {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.base+path, rd)
	if err != nil {
		return errors.New("the Plex address is not a web address")
	}
	// The token goes in a header, never in the address, so it can't end up in a log.
	req.Header.Set("X-Plex-Token", p.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Plex-Client-Identifier", "postarr-holyarrs")
	req.Header.Set("X-Plex-Product", "Postarr for HolyArrs")
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	// Which call it was, for the log: the address within Plex, without the
	// part after "?" (the token is never there, but nothing else is needed).
	call := method + " " + strings.SplitN(path, "?", 2)[0]
	away := func() error {
		return plexAway{fmt.Errorf("could not connect to Plex for %s; if this keeps happening, check that it is running. If it is, %s", call, allowHint(p.base, "plex:32400"))}
	}
	resp, err := p.c.Do(req)
	if err != nil {
		// For an https address the same refusal comes as an error of this name.
		if ue := (*url.Error)(nil); errors.As(err, &ue) && ue.Err.Error() == http.StatusText(http.StatusForbidden) {
			return away()
		}
		return errors.New("could not reach Plex; check that it is running and its address is right, and " + allowHint(p.base, "plex:32400"))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	switch {
	case noWay(resp):
		return away()
	case resp.StatusCode == http.StatusUnauthorized:
		return errors.New("Plex did not accept the token")
	case resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("Plex refused %s (403%s); check the token is the server owner's", call, brief(raw))
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		err := fmt.Errorf("Plex answered %d to %s%s", resp.StatusCode, call, brief(raw))
		if resp.StatusCode < 500 && resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusTooManyRequests {
			return plexAnswer{err}
		}
		return err
	}
	if b, ok := out.(*[]byte); ok {
		*b = raw // a picture, as Plex sent it
		return nil
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			// What went wrong, without any of the answer's own text.
			first := byte('?')
			if len(raw) > 0 {
				first = raw[0]
			}
			log.Printf("Plex %s: answer of %d bytes (%s, starts %q) not understood: %v", path, len(raw), resp.Header.Get("Content-Type"), first, err)
			return plexAnswer{errors.New("could not read Plex's answer")}
		}
	}
	return nil
}

// plexAnswer is an error that asking again won't change, such as Plex not
// having an item, unlike one from Plex being off, too slow or out of reach.
type plexAnswer struct{ error }

func plexSilent(err error) bool {
	var ans plexAnswer
	return err != nil && !errors.As(err, &ans)
}

type plexItem struct {
	RatingKey string
	Type      string
	Title     string
	Count     int // how many things a collection holds
	Index     *int
	IDs       []string // "tmdb://603", "imdb://tt0133093"
	Thumb     string   // the address of the poster Plex shows; it changes when the poster does
	Art       string   // the same for the background
	Section   string   // the library it is in
	// Selected is set on the one picture in a poster or background list that
	// is in use.
	Selected bool
}

// UnmarshalJSON reads an item by its exact key names. Plex sends both "guid"
// (one string) and "Guid" (a list), which Go would otherwise take for the same field.
func (m *plexItem) UnmarshalJSON(b []byte) error {
	var f map[string]json.RawMessage
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	_ = json.Unmarshal(f["ratingKey"], &m.RatingKey)
	_ = json.Unmarshal(f["type"], &m.Type)
	_ = json.Unmarshal(f["title"], &m.Title)
	_ = json.Unmarshal(f["thumb"], &m.Thumb)
	_ = json.Unmarshal(f["art"], &m.Art)
	// These two come as numbers or as text, and "selected" also as 1 or "1".
	m.Section = plainText(f["librarySectionID"])
	switch plainText(f["selected"]) {
	case "true", "1":
		m.Selected = true
	}
	// Plex writes this number sometimes bare and sometimes in quotes.
	if json.Unmarshal(f["childCount"], &m.Count) != nil {
		var s string
		if json.Unmarshal(f["childCount"], &s) == nil {
			m.Count, _ = strconv.Atoi(s)
		}
	}
	var n int
	if json.Unmarshal(f["index"], &n) == nil && f["index"] != nil {
		m.Index = &n
	}
	var list []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(f["Guid"], &list)
	for _, g := range list {
		m.IDs = append(m.IDs, g.ID)
	}
	// Older matches keep the id in the single string:
	// "com.plexapp.agents.imdb://tt0133093?lang=en", "...themoviedb://603?lang=en".
	var old string
	if json.Unmarshal(f["guid"], &old) == nil {
		if agent, rest, ok := strings.Cut(old, "://"); ok {
			id, _, _ := strings.Cut(rest, "?")
			switch {
			case strings.HasSuffix(agent, ".imdb"):
				m.IDs = append(m.IDs, "imdb://"+id)
			case strings.HasSuffix(agent, ".themoviedb"):
				m.IDs = append(m.IDs, "tmdb://"+id)
			}
		}
	}
	return nil
}

type plexList struct {
	MediaContainer struct {
		Directory []struct {
			Key   string `json:"key"`
			Type  string `json:"type"`
			Title string `json:"title"`
		} `json:"Directory"`
		Metadata []plexItem `json:"Metadata"`
	} `json:"MediaContainer"`
}

// load reads every movie and show in Plex with the ids it knows them by.
// It is kept for a quarter of an hour.
func (p *plex) load(ctx context.Context, force bool) error {
	p.mu.Lock()
	fresh := p.index != nil && time.Since(p.read) < 15*time.Minute
	p.mu.Unlock()
	if fresh && !force {
		return nil
	}
	var secs plexList
	if err := p.do(ctx, http.MethodGet, "/library/sections", nil, "", &secs); err != nil {
		p.note(err)
		return err
	}
	idx := map[string]string{}
	copies := map[string][]string{}
	back := map[string]int64{}
	marks := map[string]string{}
	libs := map[string]string{}
	var keys []string
	for _, d := range secs.MediaContainer.Directory {
		if d.Type != "movie" && d.Type != "show" {
			continue
		}
		keys = append(keys, d.Key)
		var all plexList
		if err := p.do(ctx, http.MethodGet, "/library/sections/"+url.PathEscape(d.Key)+"/all?includeGuids=1", nil, "", &all); err != nil {
			p.note(err)
			return err
		}
		for _, m := range all.MediaContainer.Metadata {
			marks[m.RatingKey] = m.Thumb
			libs[m.RatingKey] = d.Title
			for _, g := range m.IDs {
				if src, id, ok := strings.Cut(g, "://"); ok && (src == "tmdb" || src == "imdb") {
					// A title can be in Plex more than once (an HD and a 4K
					// library): the first copy is the one used for its file
					// details, the way HolyArrs does; pictures go to all.
					k := d.Type + ":" + src + ":" + id
					if _, ok := idx[k]; !ok {
						idx[k] = m.RatingKey
					}
					if !slices.Contains(copies[k], m.RatingKey) {
						copies[k] = append(copies[k], m.RatingKey)
					}
					if n, err := strconv.ParseInt(id, 10, 64); err == nil && src == "tmdb" && d.Type == "movie" {
						back[m.RatingKey] = n
					}
				}
			}
		}
	}
	p.mu.Lock()
	p.index, p.read, p.status = idx, time.Now(), ""
	p.back, p.secs, p.marks, p.copies, p.libs = back, keys, marks, copies, libs
	p.mu.Unlock()
	return nil
}

// recheck reads the list of titles again now, unless that was only just done.
func (p *plex) recheck(ctx context.Context) error {
	p.mu.Lock()
	recent := time.Since(p.read) < justRead
	p.mu.Unlock()
	if recent {
		return nil
	}
	return p.load(ctx, true)
}

// ready makes sure there is a list of Plex's titles to look in. Reading the
// whole of a big Plex library takes longer than a page may, so once there is
// a list an old one is used as it is and a new one is read behind the scenes.
func (p *plex) ready(ctx context.Context) error {
	if err := tripOf(ctx).left(plexID); err != nil {
		return err
	}
	p.mu.Lock()
	have := p.index != nil
	stale := time.Since(p.read) >= 15*time.Minute
	start := have && stale && !p.reading
	if start {
		p.reading = true
	}
	p.mu.Unlock()
	if !have {
		return p.load(ctx, false)
	}
	if start {
		go func() {
			c, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			_ = p.load(c, true)
			p.mu.Lock()
			p.reading = false
			p.mu.Unlock()
		}()
	}
	return nil
}

func (p *plex) note(err error) {
	p.mu.Lock()
	p.status = err.Error()
	p.mu.Unlock()
}

// state is for the page: how many titles Plex has, or what is wrong.
func (p *plex) state() (titles int, problem string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	seen := map[string]bool{}
	for _, k := range p.index {
		seen[k] = true
	}
	return len(seen), p.status
}

// find gives the Plex item for a HolyArrs title, or "" when Plex hasn't got it.
func (p *plex) find(ctx context.Context, t title) (string, error) {
	if err := p.ready(ctx); err != nil {
		return "", err
	}
	kind := "movie"
	if t.Kind != "movie" {
		kind = "show"
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if t.TMDB > 0 {
		if k := p.index[kind+":tmdb:"+strconv.FormatInt(t.TMDB, 10)]; k != "" {
			return k, nil
		}
	}
	if t.IMDb != "" {
		if k := p.index[kind+":imdb:"+t.IMDb]; k != "" {
			return k, nil
		}
	}
	return "", nil
}

// findAll gives every Plex item for a HolyArrs title, the one find gives
// first; none when Plex hasn't got it.
func (p *plex) findAll(ctx context.Context, t title) ([]string, error) {
	if err := p.ready(ctx); err != nil {
		return nil, err
	}
	kind := "movie"
	if t.Kind != "movie" {
		kind = "show"
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var keys []string
	add := func(k string) {
		for _, rk := range p.copies[k] {
			if !slices.Contains(keys, rk) {
				keys = append(keys, rk)
			}
		}
	}
	if t.TMDB > 0 {
		add(kind + ":tmdb:" + strconv.FormatInt(t.TMDB, 10))
	}
	if t.IMDb != "" {
		add(kind + ":imdb:" + t.IMDb)
	}
	return keys, nil
}

// seasons lists a show's seasons in Plex: season number -> item.
func (p *plex) seasons(ctx context.Context, showKey string) (map[int]string, error) {
	var kids plexList
	if err := p.do(ctx, http.MethodGet, "/library/metadata/"+url.PathEscape(showKey)+"/children", nil, "", &kids); err != nil {
		return nil, err
	}
	out := map[int]string{}
	for _, m := range kids.MediaContainer.Metadata {
		if m.Type == "season" && m.Index != nil {
			out[*m.Index] = m.RatingKey
		}
	}
	return out, nil
}

// upload gives a Plex item a new poster or background. Plex makes an
// uploaded picture the one in use; it is then locked, as when picked by hand
// in Plex, so Plex's own refresh of the item does not swap it back. It gives
// the address Plex now shows the picture under ("" when that couldn't be read).
func (p *plex) upload(ctx context.Context, ratingKey, art string, pic []byte) (string, error) {
	what := "posters"
	if art == "backdrop" {
		what = "arts"
	}
	ctype := "image/jpeg"
	if bytes.HasPrefix(pic, []byte("\x89PNG")) {
		ctype = "image/png"
	}
	err := p.do(ctx, http.MethodPost, "/library/metadata/"+url.PathEscape(ratingKey)+"/"+what, pic, ctype, nil)
	if err != nil {
		p.note(err)
		return "", err
	}
	// The picture is in; a lock that fails is said and tried again next time.
	it, err := p.meta(ctx, ratingKey)
	if err == nil {
		err = p.lock(ctx, it, art)
	}
	if err != nil {
		log.Printf("Plex item %s: the new %s could not be locked: %v", ratingKey, art, err)
		return "", nil
	}
	if art == "backdrop" {
		return it.Art, nil
	}
	return it.Thumb, nil
}

// meta reads one item's details: its kind, library and picture addresses.
func (p *plex) meta(ctx context.Context, ratingKey string) (plexItem, error) {
	var l plexList
	if err := p.do(ctx, http.MethodGet, "/library/metadata/"+url.PathEscape(ratingKey), nil, "", &l); err != nil {
		return plexItem{}, err
	}
	if len(l.MediaContainer.Metadata) == 0 {
		return plexItem{}, errors.New("Plex no longer has that item")
	}
	it := l.MediaContainer.Metadata[0]
	if it.RatingKey == "" {
		it.RatingKey = ratingKey
	}
	return it, nil
}

// plexTypes are Plex's numbers for the kinds of item a picture is locked on.
var plexTypes = map[string]string{"movie": "1", "show": "2", "season": "3", "collection": "18"}

// lock keeps an item's poster (or background) as it is when Plex refreshes the item.
func (p *plex) lock(ctx context.Context, it plexItem, art string) error {
	typ := plexTypes[it.Type]
	if typ == "" || it.Section == "" {
		return fmt.Errorf("Plex did not say which library its %q is in", it.Type)
	}
	field := "thumb.locked"
	if art == "backdrop" {
		field = "art.locked"
	}
	q := url.Values{"type": {typ}, "id": {it.RatingKey}, field: {"1"}}
	return p.do(ctx, http.MethodPut, "/library/sections/"+url.PathEscape(it.Section)+"/all?"+q.Encode(), nil, "", nil)
}

// libraryOf is the name of the Plex library an item is in ("" when not known).
func (p *plex) libraryOf(ratingKey string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.libs[ratingKey]
}

// mark is the address of the poster Plex showed for an item when its titles
// were last read ("" when not known).
func (p *plex) mark(ratingKey string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.marks[ratingKey]
}

// usesUpload says whether the poster Plex uses for an item is one that was
// uploaded (by this plugin or by hand), rather than one Plex found itself,
// and gives the address Plex shows it under.
func (p *plex) usesUpload(ctx context.Context, ratingKey string) (bool, string, error) {
	var l plexList
	if err := p.do(ctx, http.MethodGet, "/library/metadata/"+url.PathEscape(ratingKey)+"/posters", nil, "", &l); err != nil {
		return false, "", err
	}
	up := false
	for _, m := range l.MediaContainer.Metadata {
		if m.Selected {
			up = strings.HasPrefix(m.RatingKey, "upload://")
		}
	}
	it, err := p.meta(ctx, ratingKey)
	if err != nil {
		return false, "", err
	}
	return up, it.Thumb, nil
}

// copyName is the name HolyArrs files Plex's poster for an item under when
// it shows Plex's pictures ("Keep pictures the same"): HolyArrs asks Plex's
// resizer for the poster at these exact sizes and names the answer by its
// content, the same way it names a picture sent from here.
func (p *plex) copyName(ctx context.Context, ratingKey string) (string, error) {
	it, err := p.meta(ctx, ratingKey)
	if err != nil {
		return "", err
	}
	if it.Thumb == "" {
		return "", errors.New("Plex shows no poster for it")
	}
	var pic []byte
	if err := p.do(ctx, http.MethodGet, "/photo/:/transcode?width=1000&height=1500&format=jpeg&url="+url.QueryEscape(it.Thumb), nil, "", &pic); err != nil {
		return "", err
	}
	return hubArtName(pic), nil
}

// brief is the start of an error answer's own words, for the log: plain
// text only, tags and odd characters left out, at most 100 characters.
func brief(raw []byte) string {
	var b strings.Builder
	in, space := false, false
	for _, r := range string(raw) {
		switch {
		case r == '<':
			in = true
		case r == '>':
			in, space = false, true
		case in:
		case r == ' ' || r == '\n' || r == '\r' || r == '\t':
			space = true
		case r >= 0x20 && r < 0x7f:
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
		}
		if b.Len() >= 100 {
			break
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return ": " + b.String()
}

// plainText reads a JSON value that may be a string, a number or a yes/no as text.
func plainText(raw json.RawMessage) string {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

// collection is one collection in Plex.
type collection struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// collections lists every collection in the movie and show libraries, by name.
func (p *plex) collections(ctx context.Context) ([]collection, error) {
	if err := p.ready(ctx); err != nil {
		return nil, err
	}
	p.mu.Lock()
	if p.colls != nil && time.Since(p.collAt) < 5*time.Minute {
		out := p.colls
		p.mu.Unlock()
		return out, nil
	}
	secs := p.secs
	p.mu.Unlock()
	out := []collection{}
	for _, k := range secs {
		var l plexList
		if err := p.do(ctx, http.MethodGet, "/library/sections/"+url.PathEscape(k)+"/collections", nil, "", &l); err != nil {
			return nil, err
		}
		for _, m := range l.MediaContainer.Metadata {
			if m.RatingKey != "" && m.Title != "" {
				out = append(out, collection{Key: m.RatingKey, Name: m.Title, Count: m.Count})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	p.mu.Lock()
	p.colls, p.collAt = out, time.Now()
	p.mu.Unlock()
	return out, nil
}

// memberIDs gives the TMDB ids of the movies in a collection.
func (p *plex) memberIDs(ctx context.Context, key string) ([]int64, error) {
	var l plexList
	if err := p.do(ctx, http.MethodGet, "/library/metadata/"+url.PathEscape(key)+"/children", nil, "", &l); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []int64
	for _, m := range l.MediaContainer.Metadata {
		if id := p.back[m.RatingKey]; id > 0 {
			out = append(out, id)
		}
	}
	return out, nil
}

// plexMedia is the part of a Plex item that says what its file is like.
type plexMedia struct {
	MediaContainer struct {
		Metadata []struct {
			RatingKey string `json:"ratingKey"`
			Media     []struct {
				VideoResolution string `json:"videoResolution"`
				AudioCodec      string `json:"audioCodec"`
				Part            []struct {
					Stream []struct {
						StreamType   int    `json:"streamType"` // 1 video, 2 audio
						Codec        string `json:"codec"`
						Profile      string `json:"profile"`
						Title        string `json:"displayTitle"`
						LongTitle    string `json:"extendedDisplayTitle"`
						ColorTrc     string `json:"colorTrc"`
						DOVIPresent  bool   `json:"DOVIPresent"`
						Selected     bool   `json:"selected"`
						AudioLayout  string `json:"audioChannelLayout"`
						StreamTypeID int    `json:"-"`
					} `json:"Stream"`
				} `json:"Part"`
			} `json:"Media"`
		} `json:"Metadata"`
	} `json:"MediaContainer"`
}

func plexHeight(s string) int {
	switch s = strings.ToLower(s); s {
	case "4k":
		return 2160
	case "sd":
		return 480
	case "":
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSuffix(s, "p"))
	return n
}

// fileQuality reads resolution, HDR and audio for a title from Plex's own
// knowledge of its files. It is the fallback for a title HolyArrs has no file
// for. A show takes the resolution most of its episodes have, and the rest
// from one of those episodes.
func (p *plex) fileQuality(ctx context.Context, key string, movie bool) (quality, error) {
	var q quality
	item := key
	if !movie {
		var eps plexMedia
		if err := p.do(ctx, http.MethodGet, "/library/metadata/"+url.PathEscape(key)+"/allLeaves", nil, "", &eps); err != nil {
			return q, err
		}
		count, first := map[int]int{}, map[int]string{}
		best := 0
		for _, m := range eps.MediaContainer.Metadata {
			if len(m.Media) == 0 {
				continue
			}
			h := plexHeight(m.Media[0].VideoResolution)
			if h == 0 {
				continue
			}
			count[h]++
			if first[h] == "" {
				first[h] = m.RatingKey
			}
			if count[h] > count[best] {
				best = h
			}
		}
		if best == 0 {
			return q, nil
		}
		item = first[best]
	}
	var one plexMedia
	if err := p.do(ctx, http.MethodGet, "/library/metadata/"+url.PathEscape(item), nil, "", &one); err != nil {
		return q, err
	}
	if len(one.MediaContainer.Metadata) == 0 {
		return q, nil
	}
	// The best file of the item, when it has more than one.
	for _, m := range one.MediaContainer.Metadata[0].Media {
		h := plexHeight(m.VideoResolution)
		if h < q.Resolution || (h == q.Resolution && q.Resolution > 0) {
			continue
		}
		f := quality{Resolution: h, Audio: m.AudioCodec}
		audioSeen := false
		for _, part := range m.Part {
			for _, s := range part.Stream {
				long := strings.ToUpper(s.Title + " " + s.LongTitle)
				switch s.StreamType {
				case 1:
					if s.DOVIPresent || strings.Contains(long, "DOVI") || strings.Contains(long, "DOLBY VISION") {
						f.HDR = append(f.HDR, "DV")
					}
					switch {
					case strings.Contains(long, "HDR10+"):
						f.HDR = append(f.HDR, "HDR10+")
					case strings.Contains(long, "HDR") || s.ColorTrc == "smpte2084":
						f.HDR = append(f.HDR, "HDR10")
					case strings.Contains(long, "HLG") || s.ColorTrc == "arib-std-b67":
						f.HDR = append(f.HDR, "HLG")
					}
				case 2:
					// The track that plays by default, or else the first one.
					if audioSeen && !s.Selected {
						continue
					}
					audioSeen = true
					a := s.Codec
					if a == "dca" {
						a = "dts"
						switch {
						case strings.Contains(long, "DTS:X") || strings.Contains(long, "DTS-X"):
							a = "dtsx"
						case s.Profile != "":
							a = "dts " + s.Profile // ma, hra, es
						}
					}
					f.Audio = a
					f.Atmos = strings.Contains(long, "ATMOS")
				}
			}
		}
		if f.Audio == "dca" {
			f.Audio = "dts"
		}
		q = f
	}
	return q, nil
}
