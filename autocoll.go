package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Automatic collections, the way the Postarr app makes them: sets of
// collections (genres, decades, franchises, charts...) worked out from the
// Plex library and kept in Plex. Only collections this plugin made are ever
// changed or deleted; one of the owner's own with the same name is left alone.

type setDef struct {
	Key    string `json:"key"`
	Group  string `json:"group"`
	Name   string `json:"name"`
	Desc   string `json:"desc"`
	Movies bool   `json:"movies"`
	Shows  bool   `json:"shows"`
	Min    int    `json:"min"`
	Needs  string `json:"needs,omitempty"` // "mdblist" or "omdb" when it takes that key
}

var setDefs = []setDef{
	{"chart.imdb_top250", "Charts", "IMDb Top 250", "Films in IMDb's Top 250 chart", true, false, 1, "mdblist"},
	{"chart.letterboxd_top250", "Charts", "Letterboxd Top 250", "Letterboxd's highest-rated films", true, false, 1, "mdblist"},
	{"chart.tmdb_trending", "Charts", "Trending", "TMDB's trending titles this week (top 40)", true, true, 1, ""},
	{"chart.tmdb_popular", "Charts", "Popular", "TMDB's most popular titles (top 100)", true, true, 1, ""},
	{"chart.tmdb_top_rated", "Charts", "Top Rated", "TMDB's top-rated titles (top 200)", true, true, 1, ""},
	{"award.best_picture", "Awards", "Best Picture Winners", "Every Academy Award Best Picture winner you have", true, false, 1, "mdblist"},
	{"award.oscar_winners", "Awards", "Oscar Winners", "Films that won at least one Oscar", true, false, 1, "omdb"},
	{"award.oscar_nominees", "Awards", "Oscar Nominees", "Films nominated for an Oscar that didn't win one", true, false, 1, "omdb"},
	{"award.emmy_winners", "Awards", "Emmy Winners", "Shows that won a Primetime Emmy", false, true, 1, "omdb"},
	{"content.genre", "Content", "Genres", "One collection per genre: Action, Comedy, Drama...", true, true, 3, ""},
	{"content.franchise", "Content", "Franchises", "Film series from TMDB: Alien, Mission: Impossible...", true, false, 2, ""},
	{"rating.content_rating", "Content Rating", "Content Ratings", "One per rating: G, PG, M, MA15+, R...", true, true, 3, ""},
	{"media.resolution", "Media", "Resolution", "4K, 1080p, 720p and SD", true, false, 1, ""},
	{"media.edition", "Media", "Editions", "Director's Cut, Extended, IMAX... (Plex editions)", true, false, 2, ""},
	{"location.country", "Location", "Countries", "Where it was made: United Kingdom, South Korea, Japan...", true, true, 3, ""},
	{"location.language", "Location", "Original Language", "French, Korean, Japanese... (English is left out)", true, true, 3, ""},
	{"people.actor", "People", "Actors", "One per actor with enough films or shows in your library (top-billed cast)", true, true, 6, ""},
	{"people.director", "People", "Directors", "Films by each director", true, false, 4, ""},
	{"production.studio", "Production", "Studios", "Pixar, Marvel Studios, A24...", true, true, 5, ""},
	{"production.network", "Production", "Networks", "HBO, AMC, BBC One...", false, true, 3, ""},
	{"production.streaming", "Production", "Streaming Services", "Netflix, Disney+, Max, Prime Video, Hulu, Apple TV+, Paramount+, Peacock (where TMDB lists it streaming in the US)", true, true, 3, ""},
	{"time.decade", "Time", "Decades", "1980s, 1990s, 2000s...", true, true, 3, ""},
	{"time.year", "Time", "Years", "One per release year: 2019, 2020...", true, true, 3, ""},
	{"time.best_of_year", "Time", "Best of the Year", "\"Best of 2019\": the year's 10 highest-rated titles (years with at least the minimum number of rated titles)", true, true, 10, ""},
}

// factSets are the sets that need TMDB asked about every title once.
var factSets = map[string]bool{"content.franchise": true, "location.language": true, "production.network": true, "production.streaming": true}

var mdbLists = map[string]string{"chart.imdb_top250": "34725", "chart.letterboxd_top250": "21825", "award.best_picture": "110942"}

var tmdbCharts = map[string]struct {
	path  string
	pages int
}{"chart.tmdb_trending": {"trending", 2}, "chart.tmdb_popular": {"popular", 5}, "chart.tmdb_top_rated": {"top_rated", 10}}

// What is kept about automatic collections.
type setCfg struct {
	On  bool `json:"on"`
	Min int  `json:"min,omitempty"`
}

// listCfg is a community list being followed: its titles become a collection.
type listCfg struct {
	Name string `json:"name"`
	Ref  string `json:"ref"` // "mdblist:123", "mdblist:user/slug", "trakt:123", "trakt:user/slug"
}

// managed is one collection in Plex that this plugin made.
type managed struct {
	Set     string `json:"set"`
	Name    string `json:"name"`
	Section string `json:"section"`
}

type autoCfg struct {
	Sets    map[string]setCfg  `json:"sets,omitempty"`
	Lists   []listCfg          `json:"lists,omitempty"`
	Keep    bool               `json:"keep,omitempty"`    // bring them up to date after every full look at the library
	Pending bool               `json:"pending,omitempty"` // chosen, but not applied by the owner yet
	Managed map[string]managed `json:"managed,omitempty"`
}

// sameChoices says whether two sets of choices ask for the same collections.
func sameChoices(a, b autoCfg) bool {
	for _, d := range setDefs {
		if on := a.Sets[d.Key].On; on != b.Sets[d.Key].On || (on && minOf(a, d) != minOf(b, d)) {
			return false
		}
	}
	return slices.Equal(a.Lists, b.Lists)
}

func (st *store) autoColl() autoCfg {
	st.mu.Lock()
	defer st.mu.Unlock()
	c := st.s.AutoColl
	out := autoCfg{Keep: c.Keep, Pending: c.Pending, Sets: map[string]setCfg{}, Managed: map[string]managed{}}
	for k, v := range c.Sets {
		out.Sets[k] = v
	}
	for k, v := range c.Managed {
		out.Managed[k] = v
	}
	out.Lists = append(out.Lists, c.Lists...)
	return out
}

func (st *store) changeAutoColl(change func(*autoCfg)) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.s.AutoColl.Sets == nil {
		st.s.AutoColl.Sets = map[string]setCfg{}
	}
	if st.s.AutoColl.Managed == nil {
		st.s.AutoColl.Managed = map[string]managed{}
	}
	change(&st.s.AutoColl)
	st.write()
}

var (
	listRef  = regexp.MustCompile(`^(mdblist|trakt):([0-9]{1,12}|[A-Za-z0-9_.-]{1,80}/[A-Za-z0-9_.-]{1,120})$`)
	mdbURL   = regexp.MustCompile(`(?i)mdblist\.com/lists/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)(?:[/?#]|$)`)
	traktURL = regexp.MustCompile(`(?i)trakt\.tv/users/([A-Za-z0-9_.-]+)/lists/([A-Za-z0-9_.-]+)(?:[/?#]|$)`)
	traktNum = regexp.MustCompile(`(?i)trakt\.tv/lists/([0-9]+)(?:[/?#]|$)`)
	onlyNum  = regexp.MustCompile(`^[0-9]{1,12}$`)
	// Not a list this plugin can read: a number belongs to it, which the
	// form "user/name" has no place for.
	mdbOther = regexp.MustCompile(`(?i)mdblist\.com/lists/[^/]+/external/[0-9]`)
	onlyDots = regexp.MustCompile(`[:/]\.+(/|$)`)
)

// parseList turns what the owner typed, a list's web address or its number,
// into a list reference. A bare number is taken as an MDBList list. An address
// with something in it that can't be read is not taken at all: cut short, it
// would be the address of another list.
func parseList(s string) (string, bool) {
	s = strings.TrimSpace(s)
	ref := s
	switch {
	case mdbOther.MatchString(s):
		return "", false
	case mdbURL.MatchString(s):
		m := mdbURL.FindStringSubmatch(s)
		ref = "mdblist:" + m[1] + "/" + m[2]
	case traktURL.MatchString(s):
		m := traktURL.FindStringSubmatch(s)
		ref = "trakt:" + m[1] + "/" + m[2]
	case traktNum.MatchString(s):
		ref = "trakt:" + traktNum.FindStringSubmatch(s)[1]
	case onlyNum.MatchString(s):
		ref = "mdblist:" + s
	}
	if !listRef.MatchString(ref) || onlyDots.MatchString(ref) {
		return "", false
	}
	return ref, true
}

func listKey(ref string) string {
	sum := sha1.Sum([]byte(ref))
	return "list:" + hex.EncodeToString(sum[:6])
}

// refusedList is a list that can't be followed, as it was typed, and why.
type refusedList struct {
	listCfg
	Why string `json:"why"`
}

const mostLists = 40

// takeLists adds lists to the ones already followed, and gives the new ones
// and those that can't be added.
func takeLists(have, in []listCfg) (added []listCfg, refused []refusedList) {
	seen := map[string]string{} // a list -> the name it goes by
	for _, l := range have {
		seen[l.Ref] = l.Name
	}
	for _, l := range in {
		ref, ok := parseList(l.Ref)
		name := strings.TrimSpace(l.Name)
		why := ""
		if twin, twice := seen[ref]; name == "" {
			why = "it has no name"
		} else if utf8.RuneCountInString(name) > 120 {
			why = "a name can be up to 120 letters"
		} else if !ok {
			why = "the address is not an MDBList or Trakt list"
		} else if twice {
			why = "the same list is already here as “" + twin + "”"
		} else if len(have)+len(added) >= mostLists {
			why = "there is room for " + strconv.Itoa(mostLists) + " lists"
		}
		if why != "" {
			refused = append(refused, refusedList{l, why})
			continue
		}
		seen[ref] = name
		added = append(added, listCfg{Name: name, Ref: ref})
	}
	return added, refused
}

// cleanAutoCfg keeps only what makes sense from a page's answer, and says
// which lists it left out.
func cleanAutoCfg(in autoCfg) (autoCfg, []refusedList) {
	out := autoCfg{Keep: in.Keep, Sets: map[string]setCfg{}}
	for _, d := range setDefs {
		if c, ok := in.Sets[d.Key]; ok {
			c.Min = min(max(c.Min, 1), 500)
			out.Sets[d.Key] = c
		}
	}
	var refused []refusedList
	out.Lists, refused = takeLists(nil, in.Lists)
	return out, refused
}

// libItem is one movie or show in Plex, with what the sets are built from.
type libItem struct {
	Key, Title, Rating, Studio, Res, IMDb, Edition string
	Year                                           int
	Score                                          float64 // the audience's rating, or the critics'
	Genres, Countries, Directors, Actors           []string
	TMDB                                           int64
}

func tagsOf(raw json.RawMessage) []string {
	var t []struct {
		Tag string `json:"tag"`
	}
	_ = json.Unmarshal(raw, &t)
	var out []string
	for _, x := range t {
		if s := strings.TrimSpace(x.Tag); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// readItem reads one Plex item by its exact key names: Plex sends both
// "guid" and "Guid", which Go's reader would otherwise take for one.
func readItem(raw json.RawMessage) (libItem, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return libItem{}, false
	}
	str := func(k string) string {
		var s string
		_ = json.Unmarshal(m[k], &s)
		return strings.TrimSpace(s)
	}
	it := libItem{Key: str("ratingKey"), Title: str("title"), Rating: str("contentRating"), Studio: str("studio"),
		Edition: str("editionTitle"),
		Genres:  tagsOf(m["Genre"]), Countries: tagsOf(m["Country"]), Directors: tagsOf(m["Director"]), Actors: tagsOf(m["Role"])}
	_ = json.Unmarshal(m["year"], &it.Year)
	if json.Unmarshal(m["audienceRating"], &it.Score) != nil || it.Score <= 0 {
		_ = json.Unmarshal(m["rating"], &it.Score)
	}
	var media []struct {
		Res string `json:"videoResolution"`
	}
	if json.Unmarshal(m["Media"], &media) == nil && len(media) > 0 {
		it.Res = media[0].Res
	}
	var ids []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(m["Guid"], &ids)
	for _, g := range ids {
		switch src, id, _ := strings.Cut(g.ID, "://"); src {
		case "tmdb":
			it.TMDB, _ = strconv.ParseInt(id, 10, 64)
		case "imdb":
			it.IMDb = id
		}
	}
	return it, it.Key != ""
}

type section struct {
	Key, Kind, Title string
	Items            []libItem
}

// library reads every movie and show library in full.
func (p *plex) library(ctx context.Context) ([]section, error) {
	var secs plexList
	if err := p.do(ctx, http.MethodGet, "/library/sections", nil, "", &secs); err != nil {
		return nil, err
	}
	var out []section
	for _, d := range secs.MediaContainer.Directory {
		if d.Type != "movie" && d.Type != "show" {
			continue
		}
		var all struct {
			MediaContainer struct {
				Metadata []json.RawMessage `json:"Metadata"`
			} `json:"MediaContainer"`
		}
		if err := p.do(ctx, http.MethodGet, "/library/sections/"+url.PathEscape(d.Key)+"/all?includeGuids=1", nil, "", &all); err != nil {
			return nil, err
		}
		s := section{Key: d.Key, Kind: d.Type, Title: d.Title}
		for _, raw := range all.MediaContainer.Metadata {
			if it, ok := readItem(raw); ok {
				s.Items = append(s.Items, it)
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// The calls that change collections, the same ones Postarr and Kometa make.

func (p *plex) machine(ctx context.Context) (string, error) {
	var res struct {
		MediaContainer struct {
			ID string `json:"machineIdentifier"`
		} `json:"MediaContainer"`
	}
	if err := p.do(ctx, http.MethodGet, "/", nil, "", &res); err != nil {
		return "", err
	}
	if res.MediaContainer.ID == "" {
		return "", errors.New("Plex did not say which server it is")
	}
	return res.MediaContainer.ID, nil
}

func itemsURI(machine string, keys []string) string {
	return url.QueryEscape("server://" + machine + "/com.plexapp.plugins.library/library/metadata/" + strings.Join(keys, ","))
}

const collBatch = 100

func (p *plex) addToColl(ctx context.Context, machine, id string, keys []string) error {
	for len(keys) > 0 {
		n := min(len(keys), collBatch)
		if err := p.do(ctx, http.MethodPut, "/library/collections/"+url.PathEscape(id)+"/items?uri="+itemsURI(machine, keys[:n]), nil, "", nil); err != nil {
			return err
		}
		keys = keys[n:]
	}
	return nil
}

func (p *plex) createColl(ctx context.Context, machine string, sec section, name string, keys []string) (string, error) {
	kind := "1"
	if sec.Kind == "show" {
		kind = "2"
	}
	n := min(len(keys), collBatch)
	var res plexList
	path := "/library/collections?type=" + kind + "&title=" + url.QueryEscape(name) + "&smart=0&sectionId=" + url.QueryEscape(sec.Key) + "&uri=" + itemsURI(machine, keys[:n])
	if err := p.do(ctx, http.MethodPost, path, nil, "", &res); err != nil {
		return "", err
	}
	if len(res.MediaContainer.Metadata) == 0 || res.MediaContainer.Metadata[0].RatingKey == "" {
		return "", errors.New("Plex did not say what it made")
	}
	id := res.MediaContainer.Metadata[0].RatingKey
	return id, p.addToColl(ctx, machine, id, keys[n:])
}

func (p *plex) collKeys(ctx context.Context, id string) ([]string, error) {
	var l plexList
	if err := p.do(ctx, http.MethodGet, "/library/collections/"+url.PathEscape(id)+"/children", nil, "", &l); err != nil {
		return nil, err
	}
	var out []string
	for _, m := range l.MediaContainer.Metadata {
		out = append(out, m.RatingKey)
	}
	return out, nil
}

// errNotOurs is for a collection that has been changed into something else.
var errNotOurs = errors.New("it is no longer the collection Postarr made")

// deleteColl deletes a collection, but only after Plex confirms the thing
// with that id is a collection of that name (errNotOurs when it isn't).
func (p *plex) deleteColl(ctx context.Context, id, name string) error {
	var l plexList
	if err := p.do(ctx, http.MethodGet, "/library/metadata/"+url.PathEscape(id), nil, "", &l); err != nil {
		return err
	}
	if len(l.MediaContainer.Metadata) != 1 || l.MediaContainer.Metadata[0].Type != "collection" || l.MediaContainer.Metadata[0].Title != name {
		return errNotOurs
	}
	return p.do(ctx, http.MethodDelete, "/library/collections/"+url.PathEscape(id), nil, "", nil)
}

// Community lists.

var (
	mdbKey  = strings.TrimSpace(os.Getenv("HOLYARRS_PLUGIN_SETTING_MDBLIST_API_KEY"))
	traktID = strings.TrimSpace(os.Getenv("HOLYARRS_PLUGIN_SETTING_TRAKT_CLIENT_ID"))
)

// entry is one title on a list. Kind is "movie", "show" or "" when the list did not say.
type entry struct {
	TMDB int64
	IMDb string
	Kind string
}

func num64(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

// A list is asked for a page at a time, 1,000 titles to a page, but a service
// may send fewer than that. So another page is asked for until one has under
// lastPage titles, or is the same as the one before it.
const (
	lastPage  = 100
	listPages = 100
)

// Why a list that was asked for is not there to work with. An empty one is
// not trusted: it would take away the collection made from it.
var (
	errNoList    = errors.New("there is no such list, or it is private")
	errEmptyList = errors.New("it has no movies or shows on it")
)

func (a *app) mdbList(ctx context.Context, ref string) ([]entry, error) {
	if mdbKey == "" {
		return nil, errors.New("needs an MDBList API key")
	}
	var out []entry
	var last json.RawMessage
	for page, off := 0, 0; page < listPages; page++ {
		addr := "https://api.mdblist.com/lists/" + ref + "/items?" + url.Values{"unified": {"true"}, "limit": {"1000"}, "offset": {strconv.Itoa(off)}, "apikey": {mdbKey}}.Encode()
		var raw json.RawMessage
		if err := a.more.getJSON(ctx, "MDBList", addr, nil, &raw); err != nil {
			return nil, err
		}
		if raw == nil && page == 0 {
			return nil, errNoList
		}
		if raw == nil || bytes.Equal(raw, last) {
			break
		}
		last = raw
		var rows []map[string]any
		if json.Unmarshal(raw, &rows) != nil {
			// Not one list: an object with a list for movies and one for shows.
			var groups map[string]json.RawMessage
			if json.Unmarshal(raw, &groups) != nil {
				return nil, errors.New("could not read MDBList's answer")
			}
			if e, ok := groups["error"]; ok {
				return nil, fmt.Errorf("MDBList said: %s", strings.Trim(string(e), `"`))
			}
			known := false
			for _, g := range groups {
				var part []map[string]any
				if json.Unmarshal(g, &part) == nil {
					rows, known = append(rows, part...), true
				}
			}
			if !known {
				return nil, errors.New("could not read MDBList's answer")
			}
		}
		for _, r := range rows {
			e := entry{TMDB: num64(r["id"])}
			e.IMDb, _ = r["imdb_id"].(string)
			if k, _ := r["mediatype"].(string); k == "movie" || k == "show" {
				e.Kind = k
			}
			if e.TMDB > 0 || e.IMDb != "" {
				out = append(out, e)
			}
		}
		if len(rows) < lastPage {
			break
		}
		off += len(rows)
	}
	if len(out) == 0 {
		return nil, errEmptyList
	}
	return out, nil
}

func (a *app) traktList(ctx context.Context, ref string) ([]entry, error) {
	if traktID == "" {
		return nil, errors.New("needs a Trakt Client ID")
	}
	path := "/lists/" + ref
	if user, slug, ok := strings.Cut(ref, "/"); ok {
		path = "/users/" + user + "/lists/" + slug
	}
	// Trakt sits behind Cloudflare, which turns away a call that names no program.
	head := map[string]string{"User-Agent": "Postarr/1.0", "trakt-api-version": "2", "trakt-api-key": traktID}
	var out []entry
	var last json.RawMessage
	for page := 1; page <= listPages; page++ {
		var raw json.RawMessage
		if err := a.more.getJSON(ctx, "Trakt", "https://api.trakt.tv"+path+"/items?page="+strconv.Itoa(page)+"&limit=1000", head, &raw); err != nil {
			return nil, err
		}
		if raw == nil && page == 1 {
			return nil, errNoList
		}
		if raw == nil || bytes.Equal(raw, last) {
			break
		}
		last = raw
		var rows []struct {
			Type  string `json:"type"`
			Movie *struct {
				IDs map[string]any `json:"ids"`
			} `json:"movie"`
			Show *struct {
				IDs map[string]any `json:"ids"`
			} `json:"show"`
		}
		if json.Unmarshal(raw, &rows) != nil {
			return nil, errors.New("could not read Trakt's answer")
		}
		for _, r := range rows {
			var ids map[string]any
			switch {
			case r.Type == "movie" && r.Movie != nil:
				ids = r.Movie.IDs
			case r.Type == "show" && r.Show != nil:
				ids = r.Show.IDs
			default:
				continue // seasons and episodes are not for a collection
			}
			e := entry{TMDB: num64(ids["tmdb"]), Kind: r.Type}
			e.IMDb, _ = ids["imdb"].(string)
			out = append(out, e)
		}
		if len(rows) < lastPage {
			break
		}
	}
	if len(out) == 0 {
		return nil, errEmptyList
	}
	return out, nil
}

func (a *app) listEntries(ctx context.Context, ref string) ([]entry, error) {
	src, id, _ := strings.Cut(ref, ":")
	if src == "trakt" {
		return a.traktList(ctx, id)
	}
	return a.mdbList(ctx, id)
}

// What TMDB says of each title: its film series, original language, networks
// and where it streams. Asked once per title and kept for a month.

type fact struct {
	ID   int64    `json:"id,omitempty"`   // film series
	Name string   `json:"name,omitempty"` // film series
	Lang string   `json:"lang,omitempty"`
	Nets []string `json:"nets,omitempty"`
	Prov []string `json:"prov,omitempty"`
	At   int64    `json:"at"`
}

type factReq struct {
	Kind string
	TMDB int64
}

func (r factReq) key() string { return r.Kind + ":" + strconv.FormatInt(r.TMDB, 10) }

func (s sources) fact(kind string, it libItem) fact {
	return s.facts[factReq{kind, it.TMDB}.key()]
}

var (
	frMu    sync.Mutex
	acFacts map[string]fact
	top     map[string]int // IMDb id -> its place in the Top 250
	topAt   time.Time
)

const factAge = 30 * 24 * time.Hour

// streamers are the services that get a collection, by how TMDB names them.
var streamers = []struct{ has, name string }{
	{"netflix", "Netflix"}, {"disney", "Disney+"}, {"hbo max", "Max"}, {"max", "Max"}, {"amazon prime", "Prime Video"},
	{"prime video", "Prime Video"}, {"hulu", "Hulu"}, {"apple tv", "Apple TV+"}, {"paramount", "Paramount+"}, {"peacock", "Peacock"},
}

func streamer(provider string) string {
	p := strings.ToLower(provider)
	if strings.Contains(p, "channel") { // "Paramount+ Amazon Channel" is Amazon's shop window, not the service
		return ""
	}
	for _, s := range streamers {
		if p == s.has || strings.HasPrefix(p, s.has+" ") || (s.has != "max" && strings.Contains(p, s.has)) {
			return s.name
		}
	}
	return ""
}

var langNames = map[string]string{"en": "English", "fr": "French", "de": "German", "es": "Spanish", "it": "Italian", "pt": "Portuguese",
	"ja": "Japanese", "ko": "Korean", "zh": "Chinese", "cn": "Cantonese", "hi": "Hindi", "ru": "Russian", "sv": "Swedish", "da": "Danish",
	"no": "Norwegian", "nb": "Norwegian", "fi": "Finnish", "nl": "Dutch", "pl": "Polish", "tr": "Turkish", "ar": "Arabic", "he": "Hebrew",
	"th": "Thai", "id": "Indonesian", "fa": "Persian", "el": "Greek", "cs": "Czech", "hu": "Hungarian", "ro": "Romanian", "uk": "Ukrainian",
	"ta": "Tamil", "te": "Telugu", "ml": "Malayalam", "bn": "Bengali", "vi": "Vietnamese", "tl": "Tagalog", "is": "Icelandic", "ga": "Irish",
	"sr": "Serbian", "hr": "Croatian", "bg": "Bulgarian", "ca": "Catalan", "ms": "Malay", "ur": "Urdu", "pa": "Punjabi", "mr": "Marathi",
	"kn": "Kannada", "et": "Estonian", "lv": "Latvian", "lt": "Lithuanian", "sk": "Slovak", "sl": "Slovenian", "af": "Afrikaans", "mi": "Maori"}

func langName(code string) string {
	if n := langNames[code]; n != "" {
		return n
	}
	if code == "" || code == "xx" {
		return ""
	}
	return strings.ToUpper(code)
}

func (a *app) factFile() string { return filepath.Join(a.data, "tmdb-facts.json") }

func (a *app) askFact(ctx context.Context, r factReq) (fact, error) {
	var res struct {
		In *struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"belongs_to_collection"`
		Lang     string `json:"original_language"`
		Networks []struct {
			Name string `json:"name"`
		} `json:"networks"`
		Watch struct {
			Results map[string]struct {
				Flatrate []struct {
					Name string `json:"provider_name"`
				} `json:"flatrate"`
			} `json:"results"`
		} `json:"watch/providers"`
	}
	seg := map[string]string{"movie": "movie", "show": "tv"}[r.Kind]
	if err := a.tmdb.get(ctx, "/"+seg+"/"+strconv.FormatInt(r.TMDB, 10), url.Values{"append_to_response": {"watch/providers"}}, &res); err != nil {
		return fact{}, err
	}
	f := fact{Lang: res.Lang, At: time.Now().Unix()}
	if res.In != nil {
		f.ID, f.Name = res.In.ID, res.In.Name
	}
	for _, n := range res.Networks {
		if s := strings.TrimSpace(n.Name); s != "" {
			f.Nets = append(f.Nets, s)
		}
	}
	seen := map[string]bool{}
	for _, p := range res.Watch.Results["US"].Flatrate {
		if s := streamer(p.Name); s != "" && !seen[s] {
			seen[s] = true
			f.Prov = append(f.Prov, s)
		}
	}
	return f, nil
}

// facts gives what TMDB says of the titles, and how many of them it gave no
// answer for, now or before.
func (a *app) facts(ctx context.Context, want []factReq, tick func(done, total int)) (map[string]fact, int) {
	frMu.Lock()
	if acFacts == nil {
		acFacts = map[string]fact{}
		if b, err := os.ReadFile(a.factFile()); err == nil {
			_ = json.Unmarshal(b, &acFacts)
		}
	}
	var todo []factReq
	for _, r := range want {
		if f, ok := acFacts[r.key()]; !ok || time.Since(time.Unix(f.At, 0)) > factAge {
			todo = append(todo, r)
		}
	}
	frMu.Unlock()
	save := func() {
		frMu.Lock()
		b, _ := json.Marshal(acFacts)
		frMu.Unlock()
		if a.data != "" {
			_ = os.WriteFile(a.factFile(), b, 0o600)
		}
	}
	work := make(chan factReq)
	var wg sync.WaitGroup
	var done int
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := range work {
				f, err := a.askFact(ctx, r)
				frMu.Lock()
				if _, old := acFacts[r.key()]; errors.Is(err, errNotOnTMDB) && !old {
					f, err = fact{At: time.Now().Unix()}, nil // nothing to know, which is an answer too
				}
				if err == nil {
					acFacts[r.key()] = f
				}
				done++
				n := done
				frMu.Unlock()
				tick(n, len(todo))
				if n%200 == 0 {
					save()
				}
			}
		}()
	}
	for _, r := range todo {
		if ctx.Err() != nil {
			break
		}
		work <- r
	}
	close(work)
	wg.Wait()
	if len(todo) > 0 {
		save()
	}
	out, missing := map[string]fact{}, 0
	frMu.Lock()
	for _, r := range want {
		if f, ok := acFacts[r.key()]; ok {
			out[r.key()] = f
		} else {
			missing++
		}
	}
	frMu.Unlock()
	return out, missing
}

// top250 is IMDb's Top 250 by IMDb id, read from MDBList once a day.
func (a *app) top250(ctx context.Context) map[string]int {
	frMu.Lock()
	got, at := top, topAt
	frMu.Unlock()
	if mdbKey == "" || (got != nil && time.Since(at) < 24*time.Hour) {
		return got
	}
	rows, err := a.mdbList(ctx, mdbLists["chart.imdb_top250"])
	frMu.Lock()
	defer frMu.Unlock()
	topAt = time.Now() // a failure is not asked about again straight away
	if err != nil {
		if top == nil {
			top = map[string]int{}
			topAt = time.Now().Add(-23 * time.Hour)
		}
		return top
	}
	top = map[string]int{}
	for i, r := range rows {
		if r.IMDb != "" {
			top[r.IMDb] = i + 1
		}
	}
	return top
}

// Working out what collections there should be.

type group struct {
	Set, Name string
	Keys      []string
}

type sources struct {
	charts map[string]map[int64]bool // "chart.tmdb_popular|movie" -> TMDB ids
	lists  map[string][]entry        // a set's or followed list's titles
	facts  map[string]fact           // "movie:603" -> what TMDB says of it
	awards map[string]award          // by IMDb id
	failed map[string]string         // sets whose source could not be read, and why
	partly map[string]bool           // sets not known for every title: nothing is taken out of theirs
	notes  []string
}

func resLabel(r string) string {
	switch strings.ToLower(r) {
	case "4k":
		return "4K"
	case "1080":
		return "1080p"
	case "720":
		return "720p"
	case "":
		return ""
	}
	return "SD"
}

func ratingLabel(r string) string {
	if _, after, ok := strings.Cut(r, "/"); ok { // "au/M" -> "M"
		r = after
	}
	return strings.ToUpper(strings.TrimSpace(r))
}

func minOf(cfg autoCfg, d setDef) int {
	if c := cfg.Sets[d.Key]; c.Min > 0 {
		return c.Min
	}
	return d.Min
}

// build lists the collections one library should have.
func build(sec section, cfg autoCfg, src sources) []group {
	var out []group
	by := func(d setDef, names func(libItem) []string) {
		idx := map[string]*group{}
		var order []string
		for _, it := range sec.Items {
			seen := map[string]bool{}
			for _, n := range names(it) {
				k := strings.ToLower(n)
				if n == "" || seen[k] {
					continue
				}
				seen[k] = true
				g := idx[k]
				if g == nil {
					g = &group{Set: d.Key, Name: n}
					idx[k] = g
					order = append(order, k)
				}
				g.Keys = append(g.Keys, it.Key)
			}
		}
		sort.Strings(order)
		for _, k := range order {
			if len(idx[k].Keys) >= minOf(cfg, d) {
				out = append(out, *idx[k])
			}
		}
	}
	one := func(f func(libItem) string) func(libItem) []string {
		return func(it libItem) []string { return []string{f(it)} }
	}
	matches := func(set string, es []entry) []string {
		var keys []string
		// More than one for a title Plex has more than one of.
		byIMDb, byTMDB := map[string][]string{}, map[int64][]string{}
		for _, it := range sec.Items {
			if it.IMDb != "" {
				byIMDb[it.IMDb] = append(byIMDb[it.IMDb], it.Key)
			}
			if it.TMDB > 0 {
				byTMDB[it.TMDB] = append(byTMDB[it.TMDB], it.Key)
			}
		}
		seen := map[string]bool{}
		for _, e := range es {
			if e.Kind != "" && e.Kind != sec.Kind {
				continue
			}
			found := byIMDb[e.IMDb]
			if e.Kind == sec.Kind { // a TMDB number means nothing without its kind
				found = append(found[:len(found):len(found)], byTMDB[e.TMDB]...)
			}
			for _, k := range found {
				if !seen[k] {
					seen[k] = true
					keys = append(keys, k)
				}
			}
		}
		return keys
	}
	for _, d := range setDefs {
		if !cfg.Sets[d.Key].On || (sec.Kind == "movie" && !d.Movies) || (sec.Kind == "show" && !d.Shows) || src.failed[d.Key] != "" {
			continue
		}
		switch d.Key {
		case "content.genre":
			by(d, func(it libItem) []string { return it.Genres })
		case "location.country":
			by(d, func(it libItem) []string { return it.Countries })
		case "people.director":
			by(d, func(it libItem) []string { return it.Directors })
		case "production.studio":
			by(d, one(func(it libItem) string { return it.Studio }))
		case "rating.content_rating":
			by(d, one(func(it libItem) string { return ratingLabel(it.Rating) }))
		case "media.resolution":
			by(d, one(func(it libItem) string { return resLabel(it.Res) }))
		case "time.decade":
			by(d, one(func(it libItem) string {
				if it.Year < 1881 || it.Year > 2199 {
					return ""
				}
				return strconv.Itoa(it.Year/10*10) + "s"
			}))
		case "time.year":
			by(d, one(func(it libItem) string {
				if it.Year < 1881 || it.Year > 2199 {
					return ""
				}
				return strconv.Itoa(it.Year)
			}))
		case "content.franchise":
			by(d, one(func(it libItem) string { return src.fact(sec.Kind, it).Name }))
		case "location.language":
			by(d, one(func(it libItem) string {
				if l := src.fact(sec.Kind, it).Lang; l != "en" {
					return langName(l)
				}
				return ""
			}))
		case "production.network":
			by(d, func(it libItem) []string { return src.fact(sec.Kind, it).Nets })
		case "production.streaming":
			by(d, func(it libItem) []string { return src.fact(sec.Kind, it).Prov })
		case "media.edition":
			by(d, one(func(it libItem) string { return it.Edition }))
		case "people.actor":
			by(d, func(it libItem) []string { return it.Actors })
		case "time.best_of_year":
			years := map[int][]libItem{}
			for _, it := range sec.Items {
				if it.Score > 0 && it.Year >= 1881 && it.Year <= 2199 {
					years[it.Year] = append(years[it.Year], it)
				}
			}
			var ys []int
			for y, its := range years {
				if len(its) >= minOf(cfg, d) {
					ys = append(ys, y)
				}
			}
			sort.Ints(ys)
			for _, y := range ys {
				its := years[y]
				sort.SliceStable(its, func(i, j int) bool { return its[i].Score > its[j].Score })
				g := group{Set: d.Key, Name: "Best of " + strconv.Itoa(y)}
				for _, it := range its[:min(10, len(its))] {
					g.Keys = append(g.Keys, it.Key)
				}
				out = append(out, g)
			}
		case "award.oscar_winners", "award.oscar_nominees", "award.emmy_winners":
			var keys []string
			for _, it := range sec.Items {
				aw := src.awards[it.IMDb]
				if (d.Key == "award.oscar_winners" && aw.Oscar) || (d.Key == "award.oscar_nominees" && aw.Nominee && !aw.Oscar) || (d.Key == "award.emmy_winners" && aw.Emmy) {
					keys = append(keys, it.Key)
				}
			}
			if len(keys) >= minOf(cfg, d) {
				out = append(out, group{Set: d.Key, Name: d.Name, Keys: keys})
			}
		default:
			var keys []string
			if _, ok := tmdbCharts[d.Key]; ok {
				ids := src.charts[d.Key+"|"+sec.Kind]
				for _, it := range sec.Items {
					if ids[it.TMDB] {
						keys = append(keys, it.Key)
					}
				}
			} else {
				keys = matches(d.Key, src.lists[d.Key])
			}
			if len(keys) >= minOf(cfg, d) {
				out = append(out, group{Set: d.Key, Name: d.Name, Keys: keys})
			}
		}
	}
	for _, l := range cfg.Lists {
		k := listKey(l.Ref)
		if src.failed[k] != "" {
			continue
		}
		if keys := matches(k, src.lists[k]); len(keys) > 0 {
			out = append(out, group{Set: k, Name: l.Name, Keys: keys})
		}
	}
	return out
}

// gather reads everything the switched-on sets need from outside Plex.
func (a *app) gather(ctx context.Context, cfg autoCfg, secs []section, tick func(phase string, done, total int)) sources {
	src := sources{charts: map[string]map[int64]bool{}, lists: map[string][]entry{}, failed: map[string]string{}, partly: map[string]bool{}}
	for _, d := range setDefs {
		if !cfg.Sets[d.Key].On {
			continue
		}
		if c, ok := tmdbCharts[d.Key]; ok {
			for _, kind := range []string{"movie", "show"} {
				seg := map[string]string{"movie": "movie", "show": "tv"}[kind]
				path := "/" + seg + "/" + c.path
				if c.path == "trending" {
					path = "/trending/" + seg + "/week"
				}
				ids := map[int64]bool{}
				for page := 1; page <= c.pages; page++ {
					var res struct {
						Results []struct {
							ID int64 `json:"id"`
						} `json:"results"`
					}
					if err := a.tmdb.get(ctx, path, url.Values{"page": {strconv.Itoa(page)}}, &res); err != nil {
						src.failed[d.Key] = "TMDB could not be read"
						break
					}
					for _, r := range res.Results {
						ids[r.ID] = true
					}
				}
				if len(ids) == 0 && src.failed[d.Key] == "" {
					src.failed[d.Key] = "TMDB sent an empty chart"
				}
				src.charts[d.Key+"|"+kind] = ids
			}
		}
		if id, ok := mdbLists[d.Key]; ok {
			es, err := a.mdbList(ctx, id)
			if err != nil {
				src.failed[d.Key] = err.Error()
			}
			for i := range es { // these three are film lists
				if es[i].Kind == "" {
					es[i].Kind = "movie"
				}
			}
			src.lists[d.Key] = es
		}
	}
	needFacts, needAwards := false, false
	for _, d := range setDefs {
		if !cfg.Sets[d.Key].On {
			continue
		}
		if factSets[d.Key] {
			if a.tmdb.key == "" {
				src.failed[d.Key] = "needs a TMDB API key"
			} else {
				needFacts = true
			}
		}
		if d.Needs == "omdb" {
			if omdbKey == "" {
				src.failed[d.Key] = "needs an OMDb API key"
			} else {
				needAwards = true
			}
		}
	}
	if needFacts {
		var want []factReq
		for _, s := range secs {
			// Shows are only asked about when a set that covers shows is on.
			if s.Kind == "show" && !cfg.Sets["location.language"].On && !cfg.Sets["production.network"].On && !cfg.Sets["production.streaming"].On {
				continue
			}
			for _, it := range s.Items {
				if it.TMDB > 0 {
					want = append(want, factReq{s.Kind, it.TMDB})
				}
			}
		}
		missing := 0
		src.facts, missing = a.facts(ctx, want, func(done, total int) { tick("Asking TMDB about each title (only the first time)", done, total) })
		if missing > 0 {
			for k := range factSets {
				src.partly[k] = cfg.Sets[k].On
			}
			src.notes = append(src.notes, "TMDB did not answer for "+strconv.Itoa(missing)+" titles, so nothing is taken out of the collections made from what it says (franchises, languages, networks, streaming) this time.")
		}
		if ctx.Err() != nil {
			for k := range factSets {
				if cfg.Sets[k].On {
					src.failed[k] = "ran out of time asking TMDB"
				}
			}
		}
	}
	if needAwards {
		var ids []string
		for _, s := range secs {
			films := s.Kind == "movie" && (cfg.Sets["award.oscar_winners"].On || cfg.Sets["award.oscar_nominees"].On)
			shows := s.Kind == "show" && cfg.Sets["award.emmy_winners"].On
			if !films && !shows {
				continue
			}
			for _, it := range s.Items {
				if imdbID.MatchString(it.IMDb) {
					ids = append(ids, it.IMDb)
				}
			}
		}
		src.awards = map[string]award{}
		unknown := 0
		for i, id := range ids {
			if ctx.Err() != nil {
				break
			}
			aw := a.awards(ctx, id)
			if aw.At == 0 {
				unknown++
				for _, k := range []string{"award.oscar_winners", "award.oscar_nominees", "award.emmy_winners"} {
					src.partly[k] = cfg.Sets[k].On
				}
				continue
			}
			src.awards[id] = aw
			if i%10 == 0 {
				tick("Asking OMDb about awards", i, len(ids))
			}
		}
		if unknown > 0 {
			src.notes = append(src.notes, strconv.Itoa(unknown)+" titles have not been checked for awards yet: OMDb's free key allows about 1,000 lookups a day, so the award collections fill in over the next runs. Nothing is taken out of them until then.")
		}
	}
	for _, l := range cfg.Lists {
		es, err := a.listEntries(ctx, l.Ref)
		if err != nil {
			src.failed[listKey(l.Ref)] = err.Error()
		}
		src.lists[listKey(l.Ref)] = es
	}
	return src
}

// The run: a preview says what would change; an apply changes it.

type acRow struct {
	Name   string `json:"name"`
	Set    string `json:"set"`
	Kind   string `json:"kind"`
	Count  int    `json:"count"`
	Do     string `json:"do"` // create, update, same, skip, delete, kept, failed
	Add    int    `json:"add,omitempty"`
	Remove int    `json:"remove,omitempty"`
	Note   string `json:"note,omitempty"`
}

type acState struct {
	Running bool     `json:"running"`
	Apply   bool     `json:"apply"`
	Phase   string   `json:"phase,omitempty"`
	Done    int      `json:"done"`
	Total   int      `json:"total"`
	Err     string   `json:"err,omitempty"`
	At      string   `json:"at,omitempty"`
	Notes   []string `json:"notes,omitempty"`
	Rows    []acRow  `json:"rows,omitempty"`
}

var (
	acMu    sync.Mutex
	ac      acState
	acStale bool // the choices changed while a preview of the old ones was going
)

// previewed says whether the last thing done was a preview that went well: an
// apply only ever does what the owner has just been shown.
func (s acState) previewed() bool { return !s.Running && !s.Apply && s.At != "" && s.Err == "" }

// acForget drops what the page shows of the last run, once the choices it was
// made from have changed.
func acForget() {
	acMu.Lock()
	defer acMu.Unlock()
	if ac.Running {
		acStale = true
	} else {
		ac = acState{}
	}
}

func acGet() acState {
	acMu.Lock()
	defer acMu.Unlock()
	return ac
}

// startAC starts a preview or an apply, unless one is already going.
func (a *app) startAC(apply bool) bool {
	acMu.Lock()
	if ac.Running {
		acMu.Unlock()
		return false
	}
	ac = acState{Running: true, Apply: apply, Phase: "Reading the Plex library"}
	acStale = false
	acMu.Unlock()
	go func() {
		base := a.ctx
		if base == nil {
			base = context.Background()
		}
		ctx, cancel := context.WithTimeout(base, 40*time.Minute)
		defer cancel()
		rows, notes, err := a.runAC(ctx, apply)
		acMu.Lock()
		ac.Running, ac.Rows, ac.Notes, ac.Phase = false, rows, notes, ""
		ac.At = time.Now().UTC().Format(time.RFC3339) // shown in the time of whoever looks
		if err != nil {
			ac.Err = err.Error()
			log.Printf("automatic collections: %v", err)
		}
		if acStale && !apply {
			ac = acState{}
		}
		acMu.Unlock()
		// The Collections page should show what is there now.
		a.plex.mu.Lock()
		a.plex.colls = nil
		a.plex.mu.Unlock()
	}()
	return true
}

func setLabel(set string) string {
	for _, d := range setDefs {
		if d.Key == set {
			return d.Name
		}
	}
	return "Followed list"
}

// collsIn gives the collections Plex has in a library, by id.
func (p *plex) collsIn(ctx context.Context, sec string) (map[string]string, error) {
	var have plexList
	if err := p.do(ctx, http.MethodGet, "/library/sections/"+url.PathEscape(sec)+"/collections", nil, "", &have); err != nil {
		return nil, err
	}
	title := map[string]string{}
	for _, m := range have.MediaContainer.Metadata {
		title[m.RatingKey] = m.Title
	}
	return title, nil
}

func (a *app) runAC(ctx context.Context, apply bool) ([]acRow, []string, error) {
	tick := func(phase string, done, total int) {
		acMu.Lock()
		ac.Phase, ac.Done, ac.Total = phase, done, total
		acMu.Unlock()
	}
	cfg := a.st.autoColl()
	secs, err := a.plex.library(ctx)
	if err != nil {
		return nil, nil, err
	}
	src := a.gather(ctx, cfg, secs, tick)
	var notes []string
	listName := map[string]string{}
	for _, l := range cfg.Lists {
		listName[listKey(l.Ref)] = "“" + l.Name + "”"
	}
	for k, why := range src.failed {
		if n := listName[k]; n != "" {
			notes = append(notes, n+" could not be worked out ("+why+"), so a collection made from it stays as it was.")
		} else {
			notes = append(notes, setLabel(k)+" could not be worked out ("+why+"), so its collections were left as they are.")
		}
	}
	sort.Strings(notes)
	notes = append(notes, src.notes...)
	var machine string
	if apply {
		if machine, err = a.plex.machine(ctx); err != nil {
			return nil, notes, err
		}
	}
	var rows []acRow
	total := 0
	wanted := make([][]group, len(secs))
	for i, s := range secs {
		wanted[i] = build(s, cfg, src)
		total += len(wanted[i])
		for _, g := range wanted[i] {
			delete(listName, g.Set)
		}
	}
	for _, l := range cfg.Lists {
		if k := listKey(l.Ref); listName[k] != "" && src.failed[k] == "" {
			notes = append(notes, listName[k]+" has none of the titles in your Plex on it, so there is nothing to make a collection of.")
		}
	}
	done := 0
	for i, sec := range secs {
		// What Plex has in this library now.
		title, err := a.plex.collsIn(ctx, sec.Key)
		if err != nil {
			return rows, notes, err
		}
		// Ours, by set and name. In order, so that two runs go the same way.
		var ids []string
		for id, m := range cfg.Managed {
			if m.Section == sec.Key {
				ids = append(ids, id)
			}
		}
		sort.Slice(ids, func(i, j int) bool {
			if a, b := cfg.Managed[ids[i]].Name, cfg.Managed[ids[j]].Name; a != b {
				return a < b
			}
			return ids[i] < ids[j]
		})
		if len(sec.Items) == 0 {
			// It can look empty while the drive it is on is away.
			if len(ids) > 0 {
				notes = append(notes, "Plex shows the library “"+sec.Title+"” as empty, so its collections were left as they are.")
			}
			continue
		}
		mine := map[string]string{}
		for _, id := range ids {
			m := cfg.Managed[id]
			if _, there := title[id]; !there {
				// Deleted in Plex by hand: forget it, and make it again if still wanted.
				if apply {
					a.st.changeAutoColl(func(c *autoCfg) { delete(c.Managed, id) })
				}
				continue
			}
			if k := m.Set + "\x00" + strings.ToLower(m.Name); mine[k] == "" {
				mine[k] = id
			}
		}
		used := map[string]bool{}
		for _, g := range wanted[i] {
			if id := mine[g.Set+"\x00"+strings.ToLower(g.Name)]; id != "" {
				used[id] = true
			}
		}
		// First ours that are no longer wanted, so that their names are free.
		for _, id := range ids {
			m := cfg.Managed[id]
			if used[id] || title[id] == "" {
				continue
			}
			row := acRow{Name: m.Name, Set: setLabel(m.Set), Kind: sec.Kind, Do: "delete"}
			if src.failed[m.Set] != "" {
				row.Do, row.Note = "kept", "its source could not be read"
			} else if src.partly[m.Set] {
				row.Do, row.Note = "kept", "its source did not answer for every title"
			} else if apply {
				err := a.plex.deleteColl(ctx, id, m.Name)
				if err != nil {
					row.Do, row.Note = "kept", err.Error()
				}
				if err == nil || errors.Is(err, errNotOurs) {
					// No longer ours to look after.
					a.st.changeAutoColl(func(c *autoCfg) { delete(c.Managed, id) })
				} else {
					// Still there, as far as we know, so it stays ours, to try again.
					row.Do = "failed"
					row.Note += ". Postarr tries again the next time the collections are made"
				}
			} else if title[id] != m.Name {
				row.Do, row.Note = "kept", errNotOurs.Error()
			}
			if row.Do == "delete" {
				delete(title, id)
			}
			rows = append(rows, row)
		}
		taken := map[string]string{} // names in use, lower case, and why that one can't be had
		for id, t := range title {
			why := "you already have a collection with this name"
			if _, ours := cfg.Managed[id]; ours {
				why = "another of these collections has this name"
			}
			taken[strings.ToLower(t)] = why
		}
		for _, g := range wanted[i] {
			done++
			tick("Working through the collections", done, total)
			if ctx.Err() != nil {
				return rows, notes, errors.New("it took too long and was stopped")
			}
			row := acRow{Name: g.Name, Set: setLabel(g.Set), Kind: sec.Kind, Count: len(g.Keys)}
			id := mine[g.Set+"\x00"+strings.ToLower(g.Name)]
			switch {
			case id == "" && taken[strings.ToLower(g.Name)] != "":
				row.Do, row.Note = "skip", taken[strings.ToLower(g.Name)]
			case id == "":
				row.Do = "create"
				taken[strings.ToLower(g.Name)] = "another of these collections has this name"
				if apply {
					newID, err := a.plex.createColl(ctx, machine, sec, g.Name, g.Keys)
					if newID == "" {
						// Plex may have made it without managing to say so. Then it is
						// there now, and wasn't a moment ago.
						now, _ := a.plex.collsIn(ctx, sec.Key)
						for k, t := range now {
							if _, before := title[k]; t == g.Name && !before {
								newID = k
							}
						}
					}
					if newID != "" {
						a.st.changeAutoColl(func(c *autoCfg) { c.Managed[newID] = managed{Set: g.Set, Name: g.Name, Section: sec.Key} })
					}
					if err != nil {
						row.Do, row.Note = "failed", err.Error()
					}
				}
			default:
				now, err := a.plex.collKeys(ctx, id)
				if err != nil {
					row.Do, row.Note = "failed", err.Error()
					break
				}
				has, want := map[string]bool{}, map[string]bool{}
				for _, k := range now {
					has[k] = true
				}
				var add, drop []string
				for _, k := range g.Keys {
					want[k] = true
					if !has[k] {
						add = append(add, k)
					}
				}
				for _, k := range now {
					if !want[k] && !src.partly[g.Set] {
						drop = append(drop, k)
					}
				}
				row.Add, row.Remove, row.Do = len(add), len(drop), "same"
				if len(add)+len(drop) > 0 {
					row.Do = "update"
					if apply {
						err := a.plex.addToColl(ctx, machine, id, add)
						for _, k := range drop {
							if err != nil {
								break
							}
							err = a.plex.do(ctx, http.MethodDelete, "/library/collections/"+url.PathEscape(id)+"/items/"+url.PathEscape(k), nil, "", nil)
						}
						if err != nil {
							row.Do, row.Note = "failed", err.Error()
						}
					}
				}
			}
			rows = append(rows, row)
		}
	}
	return rows, notes, nil
}

// acKeep brings the collections up to date after a full look at the library,
// when the owner asked for that.
func (a *app) acKeep() {
	if !a.plex.on() {
		return
	}
	// Not with choices the owner hasn't seen a preview of and applied.
	if cfg := a.st.autoColl(); cfg.Keep && !cfg.Pending && len(cfg.Managed) > 0 {
		a.startAC(true)
	}
}

// acView is the Automatic collections page.
func (a *app) acView(saved bool, problem string) map[string]any {
	cfg := a.st.autoColl()
	type setRow struct {
		setDef
		On    bool `json:"on"`
		Min   int  `json:"min"`
		Ready bool `json:"ready"`
		Have  int  `json:"have"` // collections of this set in Plex now
		One   bool `json:"one"`  // a single collection: no fewest-titles number to choose
	}
	have := map[string]int{}
	for _, m := range cfg.Managed {
		have[m.Set]++
	}
	var sets []setRow
	for _, d := range setDefs {
		sets = append(sets, setRow{d, cfg.Sets[d.Key].On, minOf(cfg, d), (d.Needs != "mdblist" || mdbKey != "") && (d.Needs != "omdb" || omdbKey != ""), have[d.Key], d.Min == 1})
	}
	lists := cfg.Lists
	if lists == nil {
		lists = []listCfg{}
	}
	out := map[string]any{"view": "acoll", "plex_on": a.plex.on(), "sets": sets, "lists": lists, "keep": cfg.Keep,
		"pending": cfg.Pending, "managed": len(cfg.Managed), "job": acGet(), "saved": saved, "has_mdb": mdbKey != "", "has_trakt": traktID != ""}
	if problem != "" {
		out["error"] = problem
	}
	return out
}
