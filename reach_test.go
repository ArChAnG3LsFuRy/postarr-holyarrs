package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// gatekeeper stands in for HolyArrs between a plugin and a media server: it
// gives every call the same raw answer, and counts the calls.
func gatekeeper(t *testing.T, answer string) (*url.URL, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		c, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = io.WriteString(c, answer)
		_ = c.Close()
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return u, &calls
}

func via(c *http.Client, u *url.URL) { c.Transport.(*http.Transport).Proxy = http.ProxyURL(u) }

func quickWaits(t *testing.T) {
	was := awayWaits
	awayWaits = []time.Duration{time.Millisecond, 2 * time.Millisecond}
	t.Cleanup(func() { awayWaits = was })
}

// Whatever HolyArrs answers for a call it doesn't put through, in its old way
// or its new one and over http or https, Postarr says what is wrong and what
// to do about it, and only tries again when that can help.
func TestHolyArrsRefusals(t *testing.T) {
	quickWaits(t)
	named := func(status, why string) string {
		return "HTTP/1.1 " + status + "\r\nX-HolyArrs-Refused: " + why + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
	}
	const allow = "Also allow your own server"
	for _, c := range []struct {
		name, answer string
		again        bool // worth another try
		hint         bool // says what to allow in HolyArrs
		want         string
	}{
		{"old", "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", true, true, "could not connect to "},
		{"down", named("502 Bad Gateway", "could not connect"), true, false, "could not connect to "},
		{"no name", named("502 Bad Gateway", "name not found"), true, false, "its name was not found"},
		{"not listed", named("403 Forbidden", "not on its list"), false, true, "(not on its list); type media.test:1234 ("},
		{"port", named("403 Forbidden", "port not allowed"), false, true, "(port not allowed); type media.test:1234 ("},
		{"offline", named("403 Forbidden", "offline mode is on"), false, false, "HolyArrs is in offline mode"},
		{"local", named("403 Forbidden", "name points to a private or local address"), false, false, "use a name that leads to "},
		{"numbers", named("403 Forbidden", "addresses are not allowed, only names"), false, true, "check its address"},
		{"unheard of", named("403 Forbidden", "it is Sunday"), false, true, "(it is Sunday)"},
	} {
		for _, scheme := range []string{"http", "https"} {
			u, calls := gatekeeper(t, c.answer)
			base := scheme + "://media.test:1234"
			p := newPlex(base, "tok")
			via(p.c, u)
			err := p.do(context.Background(), http.MethodPost, "/x", []byte("pic"), "image/jpeg", nil)
			tries := int32(1)
			if c.again {
				tries = 3
			}
			check := func(name string, tries int32) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), name) || calls.Load() != tries {
					t.Errorf("%s, %s, %s: %v after %d tries", c.name, scheme, name, err, calls.Load())
					return
				}
				if strings.Contains(err.Error(), allow) != c.hint {
					t.Errorf("%s, %s, %s: what to allow: %v", c.name, scheme, name, err)
				}
			}
			check("Plex", tries)
			if !plexSilent(err) {
				t.Errorf("%s, %s: taken for an answer from Plex", c.name, scheme)
			}
			for _, m := range []*mbServer{newEmby(base, "k"), newJellyfin(base, "k")} {
				via(m.c, u)
				calls.Store(0)
				err = m.do(context.Background(), http.MethodGet, "/x", nil, "", nil)
				check(m.name, tries)
			}
		}
	}
}

// A server's own 502 or 403 is its answer: it may have done what was asked,
// so the call isn't made again, and nothing in HolyArrs is blamed.
func TestServersOwnNo(t *testing.T) {
	quickWaits(t)
	for _, c := range []struct{ status, plex, emby string }{
		{"502 Bad Gateway", "Plex answered 502", "Emby answered 502"},
		{"403 Forbidden", "Plex refused POST /x (403)", "Emby refused the call (403); check the API key"},
	} {
		u, calls := gatekeeper(t, "HTTP/1.1 "+c.status+"\r\nDate: Thu, 31 Dec 2026 00:00:00 GMT\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		p, m := newPlex("http://media.test:1234", "tok"), newEmby("http://media.test:1234", "k")
		via(p.c, u)
		via(m.c, u)
		if err := p.do(context.Background(), http.MethodPost, "/x", nil, "", nil); err == nil || !strings.HasPrefix(err.Error(), c.plex) || strings.Contains(err.Error(), "HolyArrs") || calls.Load() != 1 {
			t.Errorf("%s: %v after %d tries", c.status, err, calls.Load())
		}
		if err := m.do(context.Background(), http.MethodGet, "/x", nil, "", nil); err == nil || !strings.HasPrefix(err.Error(), c.emby) || strings.Contains(err.Error(), "HolyArrs") {
			t.Errorf("%s: %v", c.status, err)
		}
	}
}

// A call that runs out of time, before the answer or halfway through it, says
// that and not what to allow, and is no answer from Plex.
func TestOutOfTime(t *testing.T) {
	for _, half := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if half {
				_, _ = io.WriteString(w, `{"MediaContainer":{`)
				w.(http.Flusher).Flush()
			}
			<-r.Context().Done()
		}))
		p, m := newPlex(srv.URL, "tok"), newEmby(srv.URL, "k")
		p.bad, m.bad = "", ""
		var l plexList
		var pic []byte
		for name, call := range map[string]func(context.Context) error{
			"Plex":           func(c context.Context) error { return p.do(c, http.MethodGet, "/x", nil, "", &l) },
			"Plex's picture": func(c context.Context) error { return p.do(c, http.MethodGet, "/x", nil, "", &pic) },
			"Emby":           func(c context.Context) error { return m.do(c, http.MethodGet, "/x", nil, "", &l) },
		} {
			ctx, stop := context.WithTimeout(context.Background(), 60*time.Millisecond)
			err := call(ctx)
			stop()
			if want := name[:4] + " did not answer in time; check that it is running well"; err == nil || err.Error() != want || !plexSilent(err) {
				t.Errorf("%s, halfway %v: %v", name, half, err)
			}
		}
		srv.Close()
	}
}

// A new try that is cut short by the page's time doesn't hide what the first
// one found, and isn't held against Plex: the next call waits for it again.
func TestRetryCutShort(t *testing.T) {
	quickWaits(t)
	var calls atomic.Int32
	var hang atomic.Bool
	hang.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n := calls.Add(1); n == 2 && hang.Load() {
			<-r.Context().Done()
			return
		} else if n > 2 {
			_, _ = io.WriteString(w, `{}`)
			return
		}
		w.Header().Set(refusedBy, "could not connect")
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	p := newPlex(srv.URL, "tok")
	p.bad = ""
	ctx, stop := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer stop()
	if err := p.do(ctx, http.MethodGet, "/x", nil, "", nil); err == nil || !strings.HasPrefix(err.Error(), "could not connect to Plex for GET /x;") || calls.Load() != 2 {
		t.Fatalf("%v after %d tries", err, calls.Load())
	}
	calls.Store(0)
	hang.Store(false)
	if err := p.do(context.Background(), http.MethodGet, "/x", nil, "", nil); err != nil || calls.Load() != 3 {
		t.Fatalf("the next call: %v after %d tries", err, calls.Load())
	}
}

// Emby and Jellyfin wait out a short time away like Plex does, and a picture
// sent again is whole. While one stays away, only the first call waits for it.
func TestAllWaitOutADropout(t *testing.T) {
	quickWaits(t)
	var calls, away atomic.Int32
	var got atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if calls.Add(1) <= away.Load() {
			w.Header().Set(refusedBy, "could not connect")
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		got.Store(string(b))
	}))
	defer srv.Close()
	p, e, j := newPlex(srv.URL, "tok"), newEmby(srv.URL, "k"), newJellyfin(srv.URL, "k")
	p.bad, e.bad, j.bad = "", "", ""
	for name, do := range map[string]func(context.Context, string, string, []byte, string, any) error{"Plex": p.do, "Emby": e.do, "Jellyfin": j.do} {
		send := func(n int32) error {
			calls.Store(0)
			away.Store(n)
			got.Store("")
			return do(context.Background(), http.MethodPost, "/x", []byte("picture"), "image/jpeg", nil)
		}
		for n := int32(1); n <= 2; n++ {
			if err := send(n); err != nil || calls.Load() != n+1 || got.Load() != "picture" {
				t.Errorf("%s away %d times: %v after %d tries, it got %q", name, n, err, calls.Load(), got.Load())
			}
		}
		if err := send(100); err == nil || calls.Load() != 3 {
			t.Errorf("%s away: %v after %d tries", name, err, calls.Load())
		}
		if err := send(100); err == nil || calls.Load() != 1 {
			t.Errorf("%s still away: %v after %d tries", name, err, calls.Load())
		}
		if err := send(0); err != nil {
			t.Errorf("%s back: %v", name, err)
		}
		if err := send(1); err != nil || calls.Load() != 2 {
			t.Errorf("%s away again: %v after %d tries", name, err, calls.Load())
		}
	}
}

// Waiting for one server leaves a page time for the rest of its work: of a
// page's 8 seconds (here 800 ms) the first wait is taken and the second isn't.
func TestWaitsLeaveAPageTime(t *testing.T) {
	was := awayWaits
	awayWaits = []time.Duration{200 * time.Millisecond, 500 * time.Millisecond}
	defer func() { awayWaits = was }()
	ctx, stop := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer stop()
	var w way
	tries, from := 0, time.Now()
	err := w.call(ctx, func() error { tries++; return awayError{errors.New("away")} })
	if err == nil || tries != 2 || time.Since(from) > 450*time.Millisecond || w.gone {
		t.Fatalf("%v: %d tries in %v, gone %v", err, tries, time.Since(from), w.gone)
	}
}

// A connection that drops before the answer is not a matter of what HolyArrs
// lets through, and nor is a server that can't be reached for another reason:
// HolyArrs says so itself when it is.
func TestDroppedConnection(t *testing.T) {
	u, calls := gatekeeper(t, "")
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	for _, c := range []struct {
		base string
		via  *url.URL
		want string
	}{
		{"http://media.test:1234", u, "the connection to %s broke off before it answered"},
		{gone.URL, nil, "could not reach %s; check that it is running and its address is right"},
	} {
		p, m := newPlex(c.base, "tok"), newJellyfin(c.base, "k")
		p.bad, m.bad = "", ""
		if c.via != nil {
			via(p.c, c.via)
			via(m.c, c.via)
		}
		calls.Store(0)
		for name, err := range map[string]error{
			"Plex":     p.do(context.Background(), http.MethodPost, "/x", []byte("pic"), "", nil),
			"Jellyfin": m.do(context.Background(), http.MethodPost, "/x", []byte("pic"), "", nil),
		} {
			if err == nil || !strings.HasPrefix(err.Error(), strings.Replace(c.want, "%s", name, 1)) || strings.Contains(err.Error(), "allow") {
				t.Errorf("%s: %v", name, err)
			}
		}
		// It may have got the call, so it isn't sent again.
		if c.via != nil && calls.Load() != 2 {
			t.Errorf("%d calls, want one each", calls.Load())
		}
	}
}

// The Automatic page still shows how the other servers are doing when one
// takes a call and never answers it.
func TestAutomaticPageWithAHungServer(t *testing.T) {
	hung := slowServer(t, func(*http.Request) bool { return true }, func(http.ResponseWriter, *http.Request) {})
	jelly := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"Items":[{"Id":"a","Type":"Movie","ProviderIds":{"Tmdb":"348"}}],"TotalRecordCount":1}`)
	}))
	defer jelly.Close()
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `[{"id":1,"kind":"movie","title":"Alien","tmdb_id":348},{"id":2,"kind":"movie","title":"Heat","tmdb_id":949}]`)
	}))
	defer hub.Close()
	p, e, j := newPlex(hung.URL, "tok"), newEmby(hung.URL, "k"), newJellyfin(jelly.URL, "k")
	p.bad, e.bad, j.bad = "", "", ""
	a := &app{tmdb: newTMDB("", ""), jobs: map[string]*applyJob{}, st: openStore(""), hub: newHub(hub.URL, "x"), ctx: context.Background(),
		pending: map[int64]bool{}, qcache: map[int64]qEntry{}, plex: p, more: newExtra("", ""), servers: []server{e, j}}
	for _, args := range [][]string{nil, {"plex"}} {
		ctx, stop := context.WithTimeout(context.Background(), 400*time.Millisecond)
		out := a.view(ctx, "auto", args)
		stop()
		rows, _ := out["servers"].([]map[string]any)
		if len(rows) != 2 || rows[0]["name"] != "Emby" || rows[1]["name"] != "Jellyfin" {
			t.Fatalf("%v: rows %v", args, rows)
		}
		if s, _ := out["plex_problem"].(string); !strings.Contains(s, "did not answer in time") {
			t.Errorf("%v: Plex: %v", args, out["plex_problem"])
		}
		if s, _ := rows[0]["problem"].(string); !strings.Contains(s, "did not answer in time") {
			t.Errorf("%v: Emby: %v", args, rows[0])
		}
		if rows[1]["problem"] != "" || rows[1]["titles"] != 1 {
			t.Errorf("%v: Jellyfin: %v", args, rows[1])
		}
		if args != nil && (rows[1]["tested"] != true || rows[1]["all"] != 2 || rows[1]["found"] != 1 || out["sources"] == nil) {
			t.Errorf("tested: %v, sources %v", rows[1], out["sources"])
		}
	}
}

// A collection that is no longer wanted stays Postarr's to delete until Plex
// has deleted it, or shows it is now something else.
func TestUnwantedCollection(t *testing.T) {
	quickWaits(t)
	var mu sync.Mutex
	there, name, refuse := true, "Horror", ""
	deletes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if refuse != "" && strings.HasPrefix(r.Method+" "+r.URL.Path, refuse) {
			w.Header().Set(refusedBy, "could not connect")
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		coll := `{"MediaContainer":{"Metadata":[]}}`
		if there {
			coll = `{"MediaContainer":{"Metadata":[{"ratingKey":"50","type":"collection","title":"` + name + `"}]}}`
		}
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == "/library/collections/50":
			deletes++
			there = false
		case r.URL.Path == "/":
			_, _ = io.WriteString(w, `{"MediaContainer":{"machineIdentifier":"m"}}`)
		case r.URL.Path == "/library/sections":
			_, _ = io.WriteString(w, `{"MediaContainer":{"Directory":[{"key":"1","type":"movie","title":"Movies"}]}}`)
		case r.URL.Path == "/library/sections/1/collections", r.URL.Path == "/library/metadata/50":
			_, _ = io.WriteString(w, coll)
		case r.URL.Path == "/library/sections/1/all":
			_, _ = io.WriteString(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"1","title":"Heat"}]}}`)
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	for _, c := range []struct {
		name, title, refuse, do string
		mine                    bool // still Postarr's after the first go
	}{
		{"away for the look", "Horror", "GET /library/metadata/50", "failed", true},
		{"away for the delete", "Horror", "DELETE ", "failed", true},
		{"all well", "Horror", "", "delete", false},
		{"now something else", "My own", "", "kept", false},
	} {
		mu.Lock()
		there, name, refuse, deletes = true, c.title, c.refuse, 0
		mu.Unlock()
		p := newPlex(srv.URL, "tok")
		p.bad = ""
		a := &app{tmdb: newTMDB("", ""), st: openStore(t.TempDir()), ctx: context.Background(), plex: p, more: newExtra("", "")}
		a.st.changeAutoColl(func(cfg *autoCfg) {
			cfg.Managed = map[string]managed{"50": {Set: "content.genre", Name: "Horror", Section: "1"}}
		})
		run := func() acRow {
			t.Helper()
			rows, _, err := a.runAC(context.Background(), true)
			if err != nil || len(rows) != 1 {
				t.Fatalf("%s: %v, rows %+v", c.name, err, rows)
			}
			return rows[0]
		}
		if r := run(); r.Do != c.do || (r.Note == "") != (c.do == "delete") || strings.Contains(r.Note, "Postarr tries again the next time") != c.mine {
			t.Errorf("%s: %+v", c.name, r)
		}
		if _, mine := a.st.autoColl().Managed["50"]; mine != c.mine {
			t.Errorf("%s: still Postarr's: %v", c.name, mine)
		}
		if !c.mine {
			continue
		}
		mu.Lock()
		refuse = ""
		mu.Unlock()
		if r := run(); r.Do != "delete" || deletes != 1 || len(a.st.autoColl().Managed) != 0 {
			t.Errorf("%s, the next time: %+v, %d deletes, still Postarr's: %v", c.name, r, deletes, a.st.autoColl().Managed)
		}
	}
}
