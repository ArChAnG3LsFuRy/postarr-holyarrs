package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// These go through the Auto collections page the way its buttons do, with a
// Plex that keeps its collections and with the outside services played by
// the test, so that what ends up in Plex can be looked at.

type pretendColl struct {
	sec, title string
	keys       []string
}

type pretendPlex struct {
	mu      sync.Mutex
	items   map[string][]string // a library's titles, as Plex sends them
	kinds   map[string]string
	colls   map[string]*pretendColl
	next    int
	changes int                            // calls that changed something
	refuse  func(method, path string) int  // a status to answer with instead
	stall   bool                           // makes a collection, but never says so
	outside func(u *url.URL) (int, string) // TMDB, MDBList, Trakt and OMDb
	asked   map[string]int                 // how often each outside address was asked
}

func (p *pretendPlex) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.refuse != nil {
		if n := p.refuse(r.Method, r.URL.Path); n != 0 {
			w.Header().Set("Date", "x")
			w.WriteHeader(n)
			return
		}
	}
	meta := func(rows []string) {
		_, _ = io.WriteString(w, `{"MediaContainer":{"Metadata":[`+strings.Join(rows, ",")+`]}}`)
	}
	one := func(id string) string {
		c := p.colls[id]
		t, _ := json.Marshal(c.title)
		return fmt.Sprintf(`{"ratingKey":%q,"type":"collection","title":%s,"childCount":%d}`, id, t, len(c.keys))
	}
	keys := func() []string {
		_, list, _ := strings.Cut(r.URL.Query().Get("uri"), "/library/metadata/")
		return strings.Split(list, ",")
	}
	part := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if r.Method != http.MethodGet {
		p.changes++
	}
	switch {
	case r.URL.Path == "/":
		_, _ = io.WriteString(w, `{"MediaContainer":{"machineIdentifier":"m"}}`)
	case r.URL.Path == "/library/sections":
		var rows []string
		for k, kind := range p.kinds {
			rows = append(rows, fmt.Sprintf(`{"key":%q,"type":%q,"title":"Library %s"}`, k, kind, k))
		}
		sort.Strings(rows)
		_, _ = io.WriteString(w, `{"MediaContainer":{"Directory":[`+strings.Join(rows, ",")+`]}}`)
	case len(part) == 4 && part[1] == "sections" && part[3] == "all":
		meta(p.items[part[2]])
	case len(part) == 4 && part[1] == "sections" && part[3] == "collections":
		var rows []string
		for id, c := range p.colls {
			if c.sec == part[2] {
				rows = append(rows, one(id))
			}
		}
		sort.Strings(rows)
		meta(rows)
	case r.Method == http.MethodPost && r.URL.Path == "/library/collections":
		p.next++
		id := strconv.Itoa(p.next)
		p.colls[id] = &pretendColl{sec: r.URL.Query().Get("sectionId"), title: r.URL.Query().Get("title"), keys: keys()}
		if p.stall {
			c, _, _ := w.(http.Hijacker).Hijack()
			_ = c.Close()
			return
		}
		meta([]string{one(id)})
	case len(part) >= 3 && p.colls[part[2]] == nil:
		w.WriteHeader(http.StatusNotFound)
	case r.Method == http.MethodGet && len(part) == 3 && part[1] == "metadata":
		meta([]string{one(part[2])})
	case r.Method == http.MethodGet && len(part) == 4 && part[3] == "children":
		var rows []string
		for _, k := range p.colls[part[2]].keys {
			rows = append(rows, `{"ratingKey":"`+k+`"}`)
		}
		meta(rows)
	case r.Method == http.MethodPut && len(part) == 4 && part[3] == "items":
		p.colls[part[2]].keys = append(p.colls[part[2]].keys, keys()...)
	case r.Method == http.MethodDelete && len(part) == 5 && part[3] == "items":
		c := p.colls[part[2]]
		for i, k := range c.keys {
			if k == part[4] {
				c.keys = append(c.keys[:i:i], c.keys[i+1:]...)
				break
			}
		}
	case r.Method == http.MethodDelete && len(part) == 3:
		delete(p.colls, part[2])
	default:
		w.WriteHeader(http.StatusTeapot)
	}
}

// RoundTrip plays everything that isn't Plex.
func (p *pretendPlex) RoundTrip(r *http.Request) (*http.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked[r.URL.Host+r.URL.Path]++
	code, body := http.StatusNotFound, "{}"
	if p.outside != nil {
		code, body = p.outside(r.URL)
	}
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// has says what Plex has, as "title: keys", in order.
func (p *pretendPlex) has() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, c := range p.colls {
		k := append([]string(nil), c.keys...)
		sort.Strings(k)
		out = append(out, c.title+": "+strings.Join(k, " "))
	}
	sort.Strings(out)
	return strings.Join(out, "; ")
}

func (p *pretendPlex) set(f func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f()
}

func film(key, title string, tmdb int, more string) string {
	t, _ := json.Marshal(title)
	return fmt.Sprintf(`{"ratingKey":%q,"title":%s,"year":1999,"Guid":[{"id":"tmdb://%d"},{"id":"imdb://tt00000%d"}]%s}`, key, t, tmdb, tmdb, more)
}

func pretend(t *testing.T) (*app, *pretendPlex) {
	t.Helper()
	quickWaits(t)
	p := &pretendPlex{next: 100, colls: map[string]*pretendColl{}, kinds: map[string]string{"1": "movie"}, asked: map[string]int{},
		items: map[string][]string{"1": {film("1", "One", 11, `,"Genre":[{"tag":"Horror"}]`), film("2", "Two", 12, `,"Genre":[{"tag":"Horror"}]`), film("3", "Three", 13, "")}}}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	px := newPlex(srv.URL, "tok")
	px.bad = ""
	dir := t.TempDir()
	a := &app{tmdb: newTMDB("k", ""), st: openStore(dir), data: dir, ctx: context.Background(), plex: px, more: newExtra("", ""), jobs: map[string]*applyJob{}}
	a.tmdb.c = &http.Client{Transport: p}
	a.more.c = &http.Client{Transport: p}
	m, tr, om := mdbKey, traktID, omdbKey
	mdbKey, traktID, omdbKey = "k", "k", "k"
	fresh := func() {
		acMu.Lock()
		ac = acState{}
		acMu.Unlock()
		frMu.Lock()
		acFacts = nil
		frMu.Unlock()
		factMu.Lock()
		omdbCalls = 0
		factMu.Unlock()
	}
	fresh()
	t.Cleanup(func() { mdbKey, traktID, omdbKey = m, tr, om; fresh() })
	return a, p
}

// press saves choices the way the page does: the sets that are on, each with
// its fewest titles, and the lists.
func save(a *app, on map[string]int, keep bool, lists ...listCfg) map[string]any {
	var s []string
	for _, d := range setDefs {
		if n, ok := on[d.Key]; ok {
			s = append(s, "1."+strconv.Itoa(n))
		} else {
			s = append(s, "0."+strconv.Itoa(d.Min))
		}
	}
	code := "x"
	if len(lists) > 0 {
		js, _ := json.Marshal(lists)
		code += base64.RawURLEncoding.EncodeToString(js)
	}
	k := "0"
	if keep {
		k = "1"
	}
	return a.view(context.Background(), "acsave", []string{strings.Join(s, "_"), k, code})
}

func settle(t *testing.T) acState {
	t.Helper()
	for i := 0; i < 1000; i++ {
		if s := acGet(); !s.Running {
			return s
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the run never ended")
	return acState{}
}

func press(t *testing.T, a *app, what string) acState {
	t.Helper()
	a.view(context.Background(), "acrun", []string{what})
	return settle(t)
}

// both previews and applies, and checks that the preview changed nothing and
// told the truth about what the apply then did.
func both(t *testing.T, a *app, p *pretendPlex) acState {
	t.Helper()
	was, n := p.has(), p.changes
	pre := press(t, a, "preview")
	if p.has() != was || p.changes != n {
		t.Errorf("a preview changed Plex: %q to %q", was, p.has())
	}
	did := press(t, a, "apply")
	if rowsSaid(pre) != rowsSaid(did) {
		t.Errorf("the preview said\n %s\nand the apply did\n %s", rowsSaid(pre), rowsSaid(did))
	}
	return did
}

func rowsSaid(s acState) string {
	var out []string
	for _, r := range s.Rows {
		out = append(out, fmt.Sprintf("%s %s +%d -%d", r.Do, r.Name, r.Add, r.Remove))
	}
	return strings.Join(out, ", ")
}

func wantPlex(t *testing.T, p *pretendPlex, want string) {
	t.Helper()
	if got := p.has(); got != want {
		t.Errorf("Plex has %q, want %q", got, want)
	}
}

func rowsOf(ids ...int) string {
	var s []string
	for _, id := range ids {
		s = append(s, fmt.Sprintf(`{"id":%d,"mediatype":"movie"}`, id))
	}
	return "[" + strings.Join(s, ",") + "]"
}

// An address is taken whole or not at all, never cut short into the address
// of some other list.
func TestListAddresses(t *testing.T) {
	long := strings.Repeat("a", 120)
	for in, want := range map[string]string{
		"https://mdblist.com/lists/u/my-list":            "mdblist:u/my-list",
		" http://www.MDBList.com/lists/u/my-list/ ":      "mdblist:u/my-list",
		"mdblist.com/lists/u/my-list/json":               "mdblist:u/my-list",
		"https://mdblist.com/lists/u/my-list?sort=x&a=b": "mdblist:u/my-list",
		"https://mdblist.com/lists/u/my-list#top":        "mdblist:u/my-list",
		"https://mdblist.com/lists/u/" + long:            "mdblist:u/" + long,
		"https://app.trakt.tv/users/u.v/lists/a_b.c?x=1": "trakt:u.v/a_b.c",
		"https://trakt.tv/lists/12345?x":                 "trakt:12345",
		"trakt:u/x":                                      "trakt:u/x",
		"mdblist:12":                                     "mdblist:12",
		"12":                                             "mdblist:12",
		"https://mdblist.com/lists/u/my-%E6%98%A0":       "",
		"https://mdblist.com/lists/u/my-映画":              "",
		"https://mdblist.com/lists/u/my-list,":           "",
		"https://mdblist.com/lists/u/my list":            "",
		"https://mdblist.com/lists/u%20v/x":              "",
		"https://mdblist.com/lists/u/" + long + "a":      "",
		"https://mdblist.com/lists/u/external/1234":      "",
		"https://mdblist.com/lists/u":                    "",
		"https://mdblist.com/lists/../..":                "",
		"mdblist:../..":                                  "",
		"https://trakt.tv/users/u/lists/my-%E6%98%A0":    "",
		"https://trakt.tv/users/u/lists/" + long + "a":   "",
		"https://trakt.tv/users/u/watchlist":             "",
		"https://trakt.tv/lists/123abc":                  "",
		"https://trakt.tv/lists/1234567890123":           "",
		"1234567890123":                                  "",
		"":                                               "",
		"https://www.imdb.com/list/ls1":                  "",
	} {
		got, ok := parseList(in)
		if ok != (want != "") || (ok && got != want) {
			t.Errorf("parseList(%q) = %q %v, want %q", in, got, ok, want)
		}
		if ok {
			if again, ok := parseList(got); !ok || again != got {
				t.Errorf("%q was saved as %q, which is then not taken: %q %v", in, got, again, ok)
			}
		}
	}
}

// What was typed comes back when it could not be saved, each with its reason.
func TestRefusedListsComeBack(t *testing.T) {
	a, _ := pretend(t)
	bad := "https://mdblist.com/lists/u/my-%E6%98%A0"
	v := save(a, nil, false, listCfg{"Good", "12"}, listCfg{"Cut", bad}, listCfg{"Same", "mdblist:12"})
	js, _ := json.Marshal(v["refused"])
	var back []listCfg
	_ = json.Unmarshal(js, &back)
	if len(back) != 2 || back[0] != (listCfg{"Cut", bad}) || back[1] != (listCfg{"Same", "mdblist:12"}) {
		t.Errorf("came back: %s", js)
	}
	if got := a.st.autoColl().Lists; len(got) != 1 || got[0].Name != "Good" {
		t.Errorf("saved: %+v", got)
	}
}

// Making, updating and deleting, with a collection of the owner's own beside them.
func TestCollectionsFromStartToEnd(t *testing.T) {
	a, p := pretend(t)
	p.colls["50"] = &pretendColl{"1", "1990s", []string{"3"}}
	save(a, map[string]int{"content.genre": 1, "time.decade": 1}, false)
	both(t, a, p)
	wantPlex(t, p, "1990s: 3; Horror: 1 2")
	r := both(t, a, p)
	if rowsSaid(r) != "same Horror +0 -0, skip 1990s +0 -0" {
		t.Errorf("a second go: %s", rowsSaid(r))
	}
	// A whole time, not one of the clock HolyArrs runs by, for the page to show as the reader's own.
	if at, err := time.Parse(time.RFC3339, r.At); err != nil || time.Since(at).Abs() > time.Minute {
		t.Errorf("the time it was done: %q %v", r.At, err)
	}
	p.set(func() {
		p.items["1"] = []string{film("2", "Two", 12, `,"Genre":[{"tag":"Horror"}]`), film("3", "Three", 13, `,"Genre":[{"tag":"Horror"}]`)}
	})
	both(t, a, p)
	wantPlex(t, p, "1990s: 3; Horror: 2 3")
	save(a, nil, false)
	both(t, a, p)
	wantPlex(t, p, "1990s: 3")
}

// More titles than fit in one call to Plex.
func TestBigCollection(t *testing.T) {
	a, p := pretend(t)
	p.items["1"] = nil
	for i := 1; i <= 250; i++ {
		p.items["1"] = append(p.items["1"], film(strconv.Itoa(1000+i), "T", i, `,"Genre":[{"tag":"Drama"}]`))
	}
	save(a, map[string]int{"content.genre": 1}, false)
	both(t, a, p)
	if got := len(strings.Fields(p.has())); got != 251 {
		t.Errorf("Plex has %d titles, want 250", got-1)
	}
}

// Apply does what the last preview showed: choices changed since then need a
// preview of their own, whichever window Apply is pressed in.
func TestApplyNeedsItsOwnPreview(t *testing.T) {
	a, p := pretend(t)
	press(t, a, "apply")
	save(a, map[string]int{"content.genre": 1}, false)
	press(t, a, "apply")
	wantPlex(t, p, "")
	press(t, a, "preview")
	save(a, map[string]int{"time.decade": 1}, false)
	if s := acGet(); s.At != "" {
		t.Errorf("the page still shows the preview of the old choices: %+v", s)
	}
	press(t, a, "apply")
	wantPlex(t, p, "")
	both(t, a, p)
	wantPlex(t, p, "1990s: 1 2 3")
	// A save that changes nothing leaves the preview be.
	press(t, a, "preview")
	save(a, map[string]int{"time.decade": 1}, true)
	if s := acGet(); s.At == "" {
		t.Error("the preview went away though the choices are the same")
	}
}

// "Keep them up to date" follows the charts, but new choices only reach Plex
// once the owner has applied them.
func TestKeepWaitsForApply(t *testing.T) {
	a, p := pretend(t)
	save(a, map[string]int{"content.genre": 1}, true)
	both(t, a, p)
	wantPlex(t, p, "Horror: 1 2")
	save(a, map[string]int{"content.genre": 1, "time.decade": 1}, true)
	a.acKeep()
	settle(t)
	wantPlex(t, p, "Horror: 1 2")
	both(t, a, p)
	p.set(func() { p.items["1"] = append(p.items["1"], film("4", "Four", 14, `,"Genre":[{"tag":"Horror"}]`)) })
	a.acKeep()
	settle(t)
	wantPlex(t, p, "1990s: 1 2 3 4; Horror: 1 2 4")
}

// Two sets can come to the same name. One collection is made, and the preview
// says so beforehand.
func TestSameNameTwice(t *testing.T) {
	a, p := pretend(t)
	p.outside = func(u *url.URL) (int, string) { return 200, rowsOf(13) }
	save(a, map[string]int{"content.genre": 1}, false, listCfg{"horror", "12"})
	r := both(t, a, p)
	wantPlex(t, p, "Horror: 1 2")
	if last := r.Rows[len(r.Rows)-1]; last.Do != "skip" || strings.Contains(last.Note, "you already have") {
		t.Errorf("the second one: %+v", last)
	}
	// The first is no longer wanted: the second takes the name over in one go.
	save(a, nil, false, listCfg{"horror", "12"})
	both(t, a, p)
	wantPlex(t, p, "horror: 3")
}

// A source that gives no answer, or an empty one, never empties a collection.
func TestSourceAwayKeepsCollections(t *testing.T) {
	a, p := pretend(t)
	good := func(u *url.URL) (int, string) {
		switch {
		case u.Host == "api.mdblist.com":
			return 200, rowsOf(11, 12)
		case u.Host == "api.trakt.tv":
			return 200, `[{"type":"movie","movie":{"ids":{"tmdb":13}}},{"type":"season","season":{}}]`
		case strings.Contains(u.Path, "popular"):
			return 200, `{"results":[{"id":11}]}`
		}
		return 404, "{}"
	}
	p.outside = good
	save(a, map[string]int{"chart.tmdb_popular": 1, "award.best_picture": 1}, false, listCfg{"Mine", "https://trakt.tv/users/me/lists/mine"}, listCfg{"Theirs", "12"})
	both(t, a, p)
	full := "Best Picture Winners: 1 2; Mine: 3; Popular: 1; Theirs: 1 2"
	wantPlex(t, p, full)
	for name, answer := range map[string]func(*url.URL) (int, string){
		"down":      func(*url.URL) (int, string) { return 503, "" },
		"not found": func(*url.URL) (int, string) { return 404, "{}" },
		"empty": func(u *url.URL) (int, string) {
			return 200, map[bool]string{true: `{"results":[]}`, false: "[]"}[strings.Contains(u.Host, "themoviedb")]
		},
		"null":        func(*url.URL) (int, string) { return 200, "null" },
		"an error":    func(*url.URL) (int, string) { return 200, `{"error":"API limit reached"}` },
		"a web page":  func(*url.URL) (int, string) { return 200, "<html>" },
		"another way": func(*url.URL) (int, string) { return 200, `{"detail":"no"}` },
	} {
		p.set(func() { p.outside = answer })
		r := both(t, a, p)
		if got := p.has(); got != full {
			t.Errorf("%s: Plex has %q, want %q", name, got, full)
		}
		notes := strings.Join(r.Notes, "\n")
		for _, n := range []string{"“Mine”", "“Theirs”", "Popular", "Best Picture"} {
			if !strings.Contains(notes, n) {
				t.Errorf("%s: nothing is said about %s: %q", name, n, notes)
			}
		}
	}
}

// Franchises come from asking TMDB about each title. Titles it gave no answer
// for stay in the collections they are in.
func TestHalfAnswersTakeNothingOut(t *testing.T) {
	a, p := pretend(t)
	down := false
	p.outside = func(u *url.URL) (int, string) {
		switch {
		case u.Host == "www.omdbapi.com" && !down:
			return 200, `{"Awards":"Won 2 Oscars."}`
		case strings.HasPrefix(u.Path, "/3/movie/") && (!down || strings.HasSuffix(u.Path, "11")):
			if strings.HasSuffix(u.Path, "13") {
				return 404, "{}"
			}
			return 200, `{"belongs_to_collection":{"id":9,"name":"Saga"},"original_language":"fr"}`
		}
		return 503, ""
	}
	save(a, map[string]int{"content.franchise": 2, "location.language": 1, "award.oscar_winners": 1}, false)
	both(t, a, p)
	full := "French: 1 2; Oscar Winners: 1 2 3; Saga: 1 2"
	wantPlex(t, p, full)
	// What was known is lost (a new data folder after an import, say), and
	// TMDB and OMDb answer for only some titles.
	frMu.Lock()
	acFacts = map[string]fact{}
	frMu.Unlock()
	a.st.change(func(s *saved) { s.Awards = nil })
	p.set(func() { down = true })
	both(t, a, p)
	wantPlex(t, p, full)
	p.set(func() { down = false })
	both(t, a, p)
	wantPlex(t, p, full)
	// A title TMDB doesn't know is not a gap to wait for.
	p.set(func() { p.items["1"] = p.items["1"][1:] })
	save(a, map[string]int{"location.language": 1}, false)
	both(t, a, p)
	wantPlex(t, p, "French: 2")
}

// A library Plex shows as empty, as it can while a drive is away.
func TestEmptyLibraryKeepsCollections(t *testing.T) {
	a, p := pretend(t)
	save(a, map[string]int{"content.genre": 1}, false)
	both(t, a, p)
	p.set(func() { p.items["1"] = nil })
	both(t, a, p)
	wantPlex(t, p, "Horror: 1 2")
}

// A service may send fewer titles at a time than it was asked for.
func TestListsInPages(t *testing.T) {
	a, p := pretend(t)
	p.items["1"] = nil
	for i := 1; i <= 620; i++ {
		p.items["1"] = append(p.items["1"], film(strconv.Itoa(5000+i), "T", i, ""))
	}
	for _, most := range []int{100, 250, 310, 1000} {
		for _, ignores := range []bool{false, true} { // sends the same page whatever is asked
			if ignores && most < 1000 {
				continue
			}
			p.outside = func(u *url.URL) (int, string) {
				q := u.Query()
				from, _ := strconv.Atoi(q.Get("offset"))
				if n, _ := strconv.Atoi(q.Get("page")); n > 0 {
					from = (n - 1) * most
				}
				if ignores {
					from = 0
				}
				var rows []string
				for i := from + 1; i <= min(from+most, 620); i++ {
					if u.Host == "api.trakt.tv" {
						rows = append(rows, fmt.Sprintf(`{"type":"movie","movie":{"ids":{"tmdb":%d}}}`, i))
					} else {
						rows = append(rows, fmt.Sprintf(`{"id":%d,"mediatype":"movie"}`, i))
					}
				}
				return 200, "[" + strings.Join(rows, ",") + "]"
			}
			for _, ref := range []string{"mdblist:12", "trakt:12"} {
				es, err := a.listEntries(context.Background(), ref)
				seen := map[int64]bool{}
				for _, e := range es {
					seen[e.TMDB] = true
				}
				if err != nil || len(seen) != 620 {
					t.Errorf("%s, %d at a time: %d titles, %v", ref, most, len(seen), err)
				}
			}
		}
	}
}

// Plex can make a collection and then not say so in time. It is Postarr's all
// the same, not one of the owner's.
func TestMadeButNotSaid(t *testing.T) {
	a, p := pretend(t)
	save(a, map[string]int{"content.genre": 1}, false)
	press(t, a, "preview")
	p.set(func() { p.stall = true })
	if s := press(t, a, "apply"); rowsSaid(s) != "failed Horror +0 -0" {
		t.Errorf("the first go: %s", rowsSaid(s))
	}
	p.set(func() { p.stall = false })
	if s := both(t, a, p); rowsSaid(s) != "same Horror +0 -0" {
		t.Errorf("the next go: %s", rowsSaid(s))
	}
	save(a, nil, false)
	both(t, a, p)
	wantPlex(t, p, "")
}

// Two copies of a film are both on the list the film is on.
func TestBothCopiesOnAList(t *testing.T) {
	a, p := pretend(t)
	p.items["1"] = append(p.items["1"], film("9", "One, longer", 11, ""))
	p.outside = func(u *url.URL) (int, string) { return 200, rowsOf(11) }
	save(a, nil, false, listCfg{"Mine", "12"})
	both(t, a, p)
	wantPlex(t, p, "Mine: 1 9")
}

// A list with none of the owner's titles on it says so, rather than nothing.
func TestListWithNothingOfMine(t *testing.T) {
	a, p := pretend(t)
	p.outside = func(u *url.URL) (int, string) { return 200, rowsOf(99) }
	save(a, nil, false, listCfg{"Mine", "12"})
	if s := press(t, a, "preview"); !strings.Contains(strings.Join(s.Notes, ""), "“Mine”") {
		t.Errorf("notes: %q", s.Notes)
	}
}

// Plex answering with an error halfway leaves things so that the next go
// puts them right.
func TestPlexFailsPartway(t *testing.T) {
	for _, at := range []string{"POST /library/collections", "GET /library/collections/", "PUT /library/collections/", "DELETE /library/collections/"} {
		a, p := pretend(t)
		p.colls["50"] = &pretendColl{"1", "Horror", []string{"1", "3"}}
		p.colls["51"] = &pretendColl{"1", "Old", []string{"1"}}
		a.st.changeAutoColl(func(c *autoCfg) {
			c.Managed = map[string]managed{"50": {"content.genre", "Horror", "1"}, "51": {"content.genre", "Old", "1"}}
		})
		save(a, map[string]int{"content.genre": 1, "time.decade": 1}, false)
		press(t, a, "preview")
		p.set(func() {
			p.refuse = func(method, path string) int {
				if strings.HasPrefix(method+" "+path, at) {
					return 500
				}
				return 0
			}
		})
		failed := 0
		for _, r := range press(t, a, "apply").Rows {
			if r.Do == "failed" {
				failed++
			}
		}
		if failed == 0 {
			t.Errorf("%s: nothing is said to have failed", at)
		}
		p.set(func() { p.refuse = nil })
		both(t, a, p)
		wantPlex(t, p, "1990s: 1 2 3; Horror: 1 2")
	}
}

// A followed list the import can't bring over is named, and the collection
// the app made from it stays the app's.
func TestImportNamesSkippedLists(t *testing.T) {
	a, p := pretend(t)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `[]`) }))
	defer hub.Close()
	a.hub = newHub(hub.URL, "x")
	var lists []listCfg
	for i := 1; i <= 38; i++ {
		lists = append(lists, listCfg{fmt.Sprintf("L%d", i), strconv.Itoa(i)})
	}
	save(a, nil, false, lists...)
	custom, made := []string{}, []string{}
	for i, c := range [][2]string{{"Fine", "u/fine"}, {"Cut", "u/my-%E6"}, {strings.Repeat("n", 121), "u/long"}, {"Twin", "u/fine"}, {"Last", "u/last"}, {"Too many", "u/more"}} {
		custom = append(custom, fmt.Sprintf(`{"id":"c%d","name":%q,"enabled":true,"source":"mdblist","listRef":"https://mdblist.com/lists/%s"}`, i, c[0], c[1]))
		made = append(made, fmt.Sprintf(`{"section":"1","setKey":"custom","collectionKey":"c%d","title":%q,"id":"%d"}`, i, c[0], 200+i))
		p.colls[strconv.Itoa(200+i)] = &pretendColl{"1", c[0], []string{"1"}}
	}
	_ = os.WriteFile(a.data+"/postarr-export.json", []byte(`{"format":"postarr-export","version":1,"titles":[],"autoCollections":{"custom":[`+strings.Join(custom, ",")+`]},"managed":[`+strings.Join(made, ",")+`]}`), 0o600)
	v := a.importView(context.Background(), importWhat{false, false, true}, true)
	js, _ := json.Marshal(v["plan"])
	var plan struct {
		Lists, Managed, Foreign int
		Skipped                 []string `json:"nolist"`
	}
	_ = json.Unmarshal(js, &plan)
	if plan.Lists != 2 || plan.Managed != 2 || plan.Foreign != 4 || len(plan.Skipped) != 4 {
		t.Errorf("plan: %s", js)
	}
	p.outside = func(u *url.URL) (int, string) { return 200, rowsOf(11) }
	both(t, a, p)
	for _, n := range []string{"Cut", "Twin", "Too many", "Fine", "Last"} {
		if !strings.Contains(p.has(), n+": 1") {
			t.Errorf("%s is gone from Plex: %s", n, p.has())
		}
	}
}

// Looking while the library isn't read yet must not be remembered as "not a
// film series" for good.
func TestSeriesLookedUpAgain(t *testing.T) {
	a, p := pretend(t)
	p.colls["50"] = &pretendColl{"1", "Saga", nil}
	p.outside = func(u *url.URL) (int, string) {
		if strings.HasPrefix(u.Path, "/3/movie/11") {
			return 200, `{"belongs_to_collection":{"id":9,"name":"Saga"}}`
		}
		return 200, `{}`
	}
	if err := a.plex.load(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if id, err := a.collTMDB(context.Background(), "50"); id != 0 || err != nil {
		t.Fatalf("with nothing in it: %d %v", id, err)
	}
	p.set(func() { p.colls["50"].keys = []string{"1"} })
	if id, err := a.collTMDB(context.Background(), "50"); id != 9 || err != nil {
		t.Errorf("once it has a film: %d %v", id, err)
	}
}
