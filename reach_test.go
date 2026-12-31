package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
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
	was := plexWaits
	plexWaits = []time.Duration{time.Millisecond, 2 * time.Millisecond}
	t.Cleanup(func() { plexWaits = was })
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
				check(m.name, 1)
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
	hang := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n := calls.Add(1); n == 2 && hang {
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
	hang = false
	if err := p.do(context.Background(), http.MethodGet, "/x", nil, "", nil); err != nil || calls.Load() != 3 {
		t.Fatalf("the next call: %v after %d tries", err, calls.Load())
	}
}
