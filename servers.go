package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// server is a media server, beside Plex, that finished artwork is sent to:
// Emby or Jellyfin. Each is found by the address and key the owner gives in
// the plugin's settings, and is left alone when those are empty.
//
// Plex keeps its own code: it also has collections, and posters brought over
// from the Postarr app that are in it already.
type server interface {
	id() string    // "emby", "jellyfin": what its part of the saved state is kept under
	label() string // "Emby", "Jellyfin": its name in messages
	on() bool
	// load reads the server's movies and shows; force asks afresh.
	load(ctx context.Context, force bool) error
	// recheck reads the list again now, unless that was only just done.
	recheck(ctx context.Context) error
	// state is for the page: how many titles the server has, or what is wrong.
	state() (titles int, problem string)
	// find gives the server's item for a HolyArrs title, or "" when it hasn't got it.
	find(ctx context.Context, t title) (string, error)
	// seasons lists a show's seasons: season number -> item.
	seasons(ctx context.Context, show string) (map[int]string, error)
	// upload gives an item a new poster or background.
	upload(ctx context.Context, item, art string, pic []byte) error
}

// dest is one server that a picture is about to go to, and the item there.
type dest struct {
	s    server
	item string
}

// serversOn lists the servers that are set up.
func (a *app) serversOn() []server {
	var out []server
	for _, s := range a.servers {
		if s != nil && s.on() {
			out = append(out, s)
		}
	}
	return out
}

// justRead is how recent a server's list of titles has to be for a title
// missing from it to be taken as not there.
const justRead = 10 * time.Second

// How long a picture picked on a page waits for the media servers. One that
// takes the call but never answers must not use up the time the others, and
// HolyArrs itself, need. (Variables, so a test need not wait as long.)
var (
	saveTime = 2 * time.Minute  // the whole save; the page asks for a little longer
	listTime = 30 * time.Second // reading their lists of titles, all at once
	askTime  = 10 * time.Second // a question about one title
	sendTime = 40 * time.Second // giving one of them a picture
)

// Why a media server did not get a picture, in words for the page.
const (
	whySilent = "it could not be asked. Check that it is running; the Automatic page says more"
	whyLate   = "it did not answer in time. Check that it is running well"
	whyAbsent = "it doesn't have this title yet"
	whySeason = "it doesn't have this season yet"
	whyFailed = "it did not take the picture. Check that it is running"
	whyMade   = "the picture could not be made ready for it"
)

// trip follows one picture picked on a page to the media servers. It travels
// in the context of the save; the regular checks have none, and all of its
// methods do nothing then.
type trip struct {
	mu   sync.Mutex
	down map[string]error  // server id -> why it can't be asked; it is left alone for the rest of the save
	why  map[string]string // server id -> why it did not get the picture
}

type tripKey struct{}

func withTrip(ctx context.Context, r *trip) context.Context {
	return context.WithValue(ctx, tripKey{}, r)
}

func tripOf(ctx context.Context) *trip {
	r, _ := ctx.Value(tripKey{}).(*trip)
	return r
}

// fail notes why a server did not get the picture; the first reason stays.
func (r *trip) fail(id, why string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.why[id] == "" {
		if r.why == nil {
			r.why = map[string]string{}
		}
		r.why[id] = why
	}
}

// leave has a server that can't be asked left alone from here on.
func (r *trip) leave(id string, err error) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.down == nil {
		r.down = map[string]error{}
	}
	r.down[id] = err
}

// left gives the reason a server is left alone, or nil when it isn't.
func (r *trip) left(id string) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.down[id]
}

func (r *trip) reason(id string) string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.why[id]
}

// within limits a call to a media server while a picked picture is on its
// way. The regular checks are in no hurry and keep the usual limits.
func within(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if tripOf(ctx) == nil {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

// orLate is why, unless the call failed because its time was up.
func orLate(ctx context.Context, why string) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return whyLate
	}
	return why
}

// lookAgain is for a picture picked by hand. The media servers' lists of
// titles are kept for a quarter of an hour, so a title added since the last
// look is not in them yet: a server whose list doesn't have the title is
// asked for a new list before the picture is sent. All are asked at once,
// and one that can't answer is left alone for the rest of the save.
func (a *app) lookAgain(ctx context.Context, t title, art string) {
	r := tripOf(ctx)
	ctx, cancel := context.WithTimeout(ctx, listTime)
	defer cancel()
	var wg sync.WaitGroup
	again := func(id, name string, find func(context.Context, title) (string, error), recheck func(context.Context) error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			item, err := find(ctx, t)
			if err == nil && item == "" {
				if err = recheck(ctx); err == nil {
					item, err = find(ctx, t)
				}
			}
			switch {
			case err != nil:
				log.Printf("%s: %s could not be asked for its titles, so it is left out this time: %v", t.Name, name, err)
				r.fail(id, orLate(ctx, whySilent))
				r.leave(id, err)
			case item == "":
				r.fail(id, whyAbsent)
			}
		}()
	}
	if a.plex.on() {
		again(plexID, "Plex", a.plex.find, a.plex.recheck)
	}
	if _, ok := versionOf(art); !ok { // a version's poster is for Plex only
		for _, s := range a.serversOn() {
			again(s.id(), s.label(), s.find, s.recheck)
		}
	}
	wg.Wait()
}

// missed says, in words for the page, which media servers did not get the
// picture just picked, and why. It is empty when all of them did.
func (a *app) missed(r *trip, art string) string {
	if _, ok := versionOf(art); ok {
		return "" // for Plex only, and a failure there is the save's own
	}
	// The regular checks send what is missing, but only run in automatic
	// mode, and they don't send backgrounds to Plex.
	later := a.st.auto()
	var out []string
	if why := r.reason(plexID); why != "" {
		out = append(out, "Not sent to Plex: "+why+".")
		later = later && art != "backdrop"
	}
	for _, s := range a.serversOn() {
		if why := r.reason(s.id()); why != "" {
			out = append(out, "Not sent to "+s.label()+": "+why+".")
		}
	}
	if len(out) == 0 {
		return ""
	}
	if later {
		return strings.Join(out, " ") + " Automatic mode sends it at a later check."
	}
	return strings.Join(out, " ") + " Pick it again later to send it."
}

// mbServer talks to Emby or Jellyfin. The two grew from one program
// (MediaBrowser) and still share the calls used here; what differs is how the
// key is sent and that Emby's calls live under /emby.
type mbServer struct {
	kind string // "emby" or "jellyfin"
	name string
	base string
	key  string
	bad  string // why the address can't work, in words; empty when it can
	c    *http.Client
	way  way

	mu      sync.Mutex
	index   map[string]string // "movie:tmdb:123" or "show:imdb:tt1" -> item id
	read    time.Time
	status  string // the last problem, in words; empty when all is well
	reading bool   // a new list is being read behind the scenes
}

func newEmby(base, key string) *mbServer     { return newMB("emby", "Emby", base, key) }
func newJellyfin(base, key string) *mbServer { return newMB("jellyfin", "Jellyfin", base, key) }

func newMB(kind, name, base, key string) *mbServer {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base != "" && !strings.Contains(base, "://") {
		base = "http://" + base
	}
	// An address copied from Emby's own pages may already end in /emby.
	if kind == "emby" {
		base = strings.TrimSuffix(base, "/emby")
	}
	m := &mbServer{kind: kind, name: name, base: base, key: strings.TrimSpace(key), c: serverClient()}
	// HolyArrs lets a plugin reach names only, never an address written as numbers.
	if u, err := url.Parse(base); err == nil && net.ParseIP(u.Hostname()) != nil {
		m.bad = "the " + name + " address is written as numbers (" + u.Hostname() + "), and HolyArrs only lets a plugin reach a name. Use the server's name instead, like http://" + kind + ":8096 (or http://host.docker.internal:8096 when " + name + " runs on the same computer outside Docker), then " + allowHint("", kind+":8096")
	}
	return m
}

// allowHint says where in HolyArrs the owner lets this plugin reach a server
// on their own network, and what to type there: the name and port from the
// address in the settings, or the example when that address can't be used.
// HolyArrs takes a name without a dot (a Docker container's) only with its
// port, and never localhost, which would be the plugin's own container.
func allowHint(base, example string) string {
	what, also := example, ""
	if u, err := url.Parse(base); err == nil && u.Hostname() != "" && net.ParseIP(u.Hostname()) == nil {
		h, port := strings.ToLower(strings.TrimSuffix(u.Hostname(), ".")), u.Port()
		local := h == "localhost" || strings.HasSuffix(h, ".localhost")
		if local {
			h = "host.docker.internal"
		}
		if port == "" && (local || !strings.Contains(h, ".")) {
			_, port, _ = net.SplitHostPort(example)
			if u.Scheme == "https" && !local {
				port = "443" // where that address leads
			} else {
				also = ". The address in the settings has no port, so change it to " + u.Scheme + "://" + h + ":" + port + " too"
			}
		}
		what = h
		if port != "" {
			what += ":" + port
		}
		if local {
			also = ". HolyArrs never lets a plugin reach localhost, so change the address in the settings to " + u.Scheme + "://" + what + " too"
		}
	}
	return "type " + what + " (the name and port, without http://) under Also allow your own server: in HolyArrs open System > Add-ons, Postarr, Your choices (on the Choices tab), then select Save" + also
}

func (m *mbServer) id() string    { return m.kind }
func (m *mbServer) label() string { return m.name }
func (m *mbServer) on() bool      { return m != nil && m.base != "" && m.key != "" }

// do makes a call to the server, and waits out a short time without a way there.
func (m *mbServer) do(ctx context.Context, method, path string, body []byte, ctype string, out any) error {
	if m.bad != "" {
		return errors.New(m.bad)
	}
	return m.way.call(ctx, func() error { return m.once(ctx, method, path, body, ctype, out) })
}

func (m *mbServer) once(ctx context.Context, method, path string, body []byte, ctype string, out any) error {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	prefix := ""
	if m.kind == "emby" {
		prefix = "/emby"
	}
	req, err := http.NewRequestWithContext(ctx, method, m.base+prefix+path, rd)
	if err != nil {
		return errors.New("the " + m.name + " address is not a web address")
	}
	// The key goes in a header, never in the address, so it can't end up in a log.
	if m.kind == "emby" {
		req.Header.Set("X-Emby-Token", m.key)
	} else {
		req.Header.Set("Authorization", `MediaBrowser Client="Postarr for HolyArrs", Device="HolyArrs", DeviceId="postarr-holyarrs", Version="`+version+`", Token="`+m.key+`"`)
	}
	req.Header.Set("Accept", "application/json")
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := m.c.Do(req)
	if err != nil {
		return notReached(m.name, "", m.base, m.kind+":8096", err)
	}
	defer resp.Body.Close()
	if why, no := refusal(resp); no {
		err := notReached(m.name, "", m.base, m.kind+":8096", why)
		if why == "" { // or its own no: not every version is sure to put a date on it
			err = fmt.Errorf("%w, or check the API key is an administrator's", err)
		}
		return err
	}
	raw, cut := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return errors.New(m.name + " did not accept the API key")
	case resp.StatusCode == http.StatusForbidden:
		return errors.New(m.name + " refused the call (403); check the API key is an administrator's")
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return fmt.Errorf("%s answered %d", m.name, resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			if cut != nil {
				return brokeOff(m.name, cut)
			}
			// What went wrong, without any of the answer's own text.
			log.Printf("%s %s: answer of %d bytes (%s) not understood: %v", m.name, path, len(raw), resp.Header.Get("Content-Type"), err)
			return errors.New("could not read " + m.name + "'s answer")
		}
	}
	return nil
}

// mbList is a list of items as Emby and Jellyfin both send it.
type mbList struct {
	Items []struct {
		ID          string            `json:"Id"`
		Type        string            `json:"Type"` // Movie, Series, Season
		IndexNumber *int              `json:"IndexNumber"`
		ProviderIDs map[string]string `json:"ProviderIds"`
	} `json:"Items"`
	Total int `json:"TotalRecordCount"`
}

// mbPage is how many items are asked for at a time.
const mbPage = 500

// load reads every movie and show the server has, with the ids it knows them
// by. It is kept for a quarter of an hour.
func (m *mbServer) load(ctx context.Context, force bool) error {
	m.mu.Lock()
	fresh := m.index != nil && time.Since(m.read) < 15*time.Minute
	m.mu.Unlock()
	if fresh && !force {
		return nil
	}
	idx := map[string]string{}
	for start := 0; start < 1_000_000; start += mbPage {
		var l mbList
		q := "/Items?Recursive=true&IncludeItemTypes=Movie,Series&Fields=ProviderIds&EnableImages=false&EnableUserData=false&StartIndex=" +
			strconv.Itoa(start) + "&Limit=" + strconv.Itoa(mbPage)
		if err := m.do(ctx, http.MethodGet, q, nil, "", &l); err != nil {
			m.note(err)
			return err
		}
		for _, it := range l.Items {
			kind := "movie"
			switch it.Type {
			case "Movie":
			case "Series":
				kind = "show"
			default:
				continue
			}
			// The names are written Tmdb and Imdb, but not by every version alike.
			for src, v := range it.ProviderIDs {
				if v = strings.TrimSpace(v); v == "" {
					continue
				}
				switch strings.ToLower(src) {
				case "tmdb":
					idx[kind+":tmdb:"+v] = it.ID
				case "imdb":
					idx[kind+":imdb:"+v] = it.ID
				}
			}
		}
		if len(l.Items) < mbPage || (l.Total > 0 && start+len(l.Items) >= l.Total) {
			break
		}
	}
	m.mu.Lock()
	m.index, m.read, m.status = idx, time.Now(), ""
	m.mu.Unlock()
	return nil
}

func (m *mbServer) recheck(ctx context.Context) error {
	m.mu.Lock()
	recent := time.Since(m.read) < justRead
	m.mu.Unlock()
	if recent {
		return nil
	}
	return m.load(ctx, true)
}

// ready makes sure there is a list of the server's titles to look in: once
// there is one an old list is used as it is and a new one is read behind the
// scenes, so a page never waits for a big library.
func (m *mbServer) ready(ctx context.Context) error {
	if err := tripOf(ctx).left(m.id()); err != nil {
		return err
	}
	m.mu.Lock()
	have := m.index != nil
	stale := time.Since(m.read) >= 15*time.Minute
	start := have && stale && !m.reading
	if start {
		m.reading = true
	}
	m.mu.Unlock()
	if !have {
		return m.load(ctx, false)
	}
	if start {
		go func() {
			c, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			_ = m.load(c, true)
			m.mu.Lock()
			m.reading = false
			m.mu.Unlock()
		}()
	}
	return nil
}

func (m *mbServer) note(err error) {
	m.mu.Lock()
	m.status = err.Error()
	m.mu.Unlock()
}

func (m *mbServer) state() (titles int, problem string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	for _, k := range m.index {
		seen[k] = true
	}
	return len(seen), m.status
}

func (m *mbServer) find(ctx context.Context, t title) (string, error) {
	if err := m.ready(ctx); err != nil {
		return "", err
	}
	kind := "movie"
	if t.Kind != "movie" {
		kind = "show"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if t.TMDB > 0 {
		if k := m.index[kind+":tmdb:"+strconv.FormatInt(t.TMDB, 10)]; k != "" {
			return k, nil
		}
	}
	if t.IMDb != "" {
		if k := m.index[kind+":imdb:"+t.IMDb]; k != "" {
			return k, nil
		}
	}
	return "", nil
}

func (m *mbServer) seasons(ctx context.Context, show string) (map[int]string, error) {
	var l mbList
	if err := m.do(ctx, http.MethodGet, "/Items?ParentId="+url.QueryEscape(show)+"&IncludeItemTypes=Season&EnableImages=false&EnableUserData=false", nil, "", &l); err != nil {
		return nil, err
	}
	out := map[int]string{}
	for _, it := range l.Items {
		if it.Type == "Season" && it.IndexNumber != nil {
			out[*it.IndexNumber] = it.ID
		}
	}
	return out, nil
}

// upload gives an item a new poster ("Primary") or its first background.
// Both servers take the picture as base64 text, with its real kind named.
// A server may add a background after the ones it has rather than replace
// the first (Jellyfin does), so a new one is then moved to the front, where
// it is the one shown; the older ones stay behind it.
func (m *mbServer) upload(ctx context.Context, item, art string, pic []byte) error {
	what := "Primary"
	var before []mbImage
	if art == "backdrop" {
		what = "Backdrop/0"
		var err error
		if before, err = m.backdrops(ctx, item); err != nil {
			log.Printf("%s item %s: could not list its backgrounds, so the new one may not be put first: %v", m.name, item, err)
			before = nil
		}
	}
	ctype := "image/jpeg"
	if bytes.HasPrefix(pic, []byte("\x89PNG")) {
		ctype = "image/png"
	}
	body := make([]byte, base64.StdEncoding.EncodedLen(len(pic)))
	base64.StdEncoding.Encode(body, pic)
	err := m.do(ctx, http.MethodPost, "/Items/"+url.PathEscape(item)+"/Images/"+what, body, ctype, nil)
	if err != nil {
		m.note(err)
		return err
	}
	if art == "backdrop" && before != nil {
		if err := m.toFront(ctx, item, before); err != nil {
			// The picture is there; it is said, not sent again (that would add another).
			log.Printf("%s item %s: the new background was saved but could not be put first: %v", m.name, item, err)
		}
	}
	return nil
}

// mbImage is one of an item's pictures, as Emby and Jellyfin list them.
type mbImage struct {
	ImageType  string `json:"ImageType"`
	ImageIndex *int   `json:"ImageIndex"`
	Path       string `json:"Path"`
}

// backdrops lists an item's backgrounds, first first.
func (m *mbServer) backdrops(ctx context.Context, item string) ([]mbImage, error) {
	var all []mbImage
	if err := m.do(ctx, http.MethodGet, "/Items/"+url.PathEscape(item)+"/Images", nil, "", &all); err != nil {
		return nil, err
	}
	var out []mbImage
	for _, im := range all {
		if im.ImageType == "Backdrop" {
			out = append(out, im)
		}
	}
	return out, nil
}

// toFront moves the background that wasn't there before (before) to the
// front. One that replaced the first in place leaves nothing to move.
func (m *mbServer) toFront(ctx context.Context, item string, before []mbImage) error {
	after, err := m.backdrops(ctx, item)
	if err != nil {
		return err
	}
	had := map[string]bool{}
	for _, im := range before {
		had[im.Path] = true
	}
	at := -1
	for i, im := range after {
		if im.Path != "" && !had[im.Path] {
			at = i
			if im.ImageIndex != nil {
				at = *im.ImageIndex
			}
		}
	}
	if at == -1 && len(after) > len(before) {
		at = len(after) - 1 // added, though the paths don't say which: the last
	}
	if at <= 0 {
		return nil
	}
	return m.do(ctx, http.MethodPost, "/Items/"+url.PathEscape(item)+"/Images/Backdrop/"+strconv.Itoa(at)+"/Index?newIndex=0", nil, "", nil)
}
