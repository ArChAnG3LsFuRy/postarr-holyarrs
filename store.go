package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

// badgeCfg is one badge: on or off, and where its anchor sits on the poster
// (0 to 1 across and down).
type badgeCfg struct {
	On bool    `json:"on"`
	X  float64 `json:"x"`
	Y  float64 `json:"y"`
}

// layout is every badge's place. The defaults are Postarr's.
// all lists every badge, for code that treats them alike.
func (l *layout) all() []*badgeCfg {
	return []*badgeCfg{&l.Resolution, &l.Audio, &l.IMDb, &l.RT, &l.Metacritic, &l.Letterboxd, &l.TMDB,
		&l.Audience, &l.Trakt, &l.ContentRating, &l.Edition, &l.Language, &l.Source, &l.Runtime, &l.Versions,
		&l.AudioLangs, &l.SubLangs, &l.Status, &l.Episodes, &l.New,
		&l.HDR, &l.Streaming, &l.Network, &l.Studio, &l.Trending, &l.Popular, &l.OscarWin, &l.OscarNom, &l.Emmy, &l.Top250}
}

type layout struct {
	Resolution    badgeCfg `json:"resolution"`
	Audio         badgeCfg `json:"audio"`
	IMDb          badgeCfg `json:"imdb"`
	RT            badgeCfg `json:"rt"`
	Metacritic    badgeCfg `json:"metacritic"`
	Letterboxd    badgeCfg `json:"letterboxd"`
	TMDB          badgeCfg `json:"tmdb"`
	Audience      badgeCfg `json:"audience"`
	Trakt         badgeCfg `json:"trakt"`
	ContentRating badgeCfg `json:"content_rating"`
	Edition       badgeCfg `json:"edition"`
	Language      badgeCfg `json:"language"`
	Source        badgeCfg `json:"source"`
	Runtime       badgeCfg `json:"runtime"`
	Versions      badgeCfg `json:"versions"`
	AudioLangs    badgeCfg `json:"audio_langs"`
	SubLangs      badgeCfg `json:"sub_langs"`
	Status        badgeCfg `json:"status"`
	Episodes      badgeCfg `json:"episodes"`
	New           badgeCfg `json:"new"`
	HDR           badgeCfg `json:"hdr"`
	Streaming     badgeCfg `json:"streaming"`
	Network       badgeCfg `json:"network"`
	Studio        badgeCfg `json:"studio"`
	Trending      badgeCfg `json:"trending"`
	Popular       badgeCfg `json:"popular"`
	OscarWin      badgeCfg `json:"oscar_winner"`
	OscarNom      badgeCfg `json:"oscar_nominee"`
	Emmy          badgeCfg `json:"emmy_winner"`
	Top250        badgeCfg `json:"imdb_top250"`
	// Opacity is how dark the box behind each badge is, 0 to 100. Nothing
	// set means 78, the same as Postarr.
	Opacity *int `json:"opacity,omitempty"`
	// Size is how big the badges are, as a percentage of the usual size.
	Size *int `json:"size,omitempty"`
}

// size is the badge size as a whole percentage, 100 being the usual.
func (l layout) size() int {
	if l.Size == nil {
		return 100
	}
	return min(max(*l.Size, 50), 200)
}

// opacity is the badge background's darkness as a whole percentage.
func (l layout) opacity() int {
	if l.Opacity == nil {
		return defaultOpacity
	}
	return min(max(*l.Opacity, 0), 100)
}

func defaultLayout() layout {
	return layout{
		Resolution: badgeCfg{On: true, X: 0.04, Y: 0.05},
		Audio:      badgeCfg{On: false, X: 0.50, Y: 0.06},
		IMDb:       badgeCfg{On: false, X: 0.04, Y: 0.30},
		RT:         badgeCfg{On: false, X: 0.04, Y: 0.38},
		Metacritic: badgeCfg{On: false, X: 0.04, Y: 0.46},
		Letterboxd: badgeCfg{On: false, X: 0.04, Y: 0.54},
		TMDB:       badgeCfg{On: false, X: 0.04, Y: 0.62},
		// The rest sit where Postarr puts them.
		Audience:      badgeCfg{X: 0.04, Y: 0.70},
		Trakt:         badgeCfg{X: 0.04, Y: 0.78},
		ContentRating: badgeCfg{X: 0.96, Y: 0.06},
		Edition:       badgeCfg{X: 0.50, Y: 0.13},
		Language:      badgeCfg{X: 0.96, Y: 0.13},
		Source:        badgeCfg{X: 0.96, Y: 0.21},
		Runtime:       badgeCfg{X: 0.04, Y: 0.21},
		Versions:      badgeCfg{X: 0.96, Y: 0.29},
		AudioLangs:    badgeCfg{X: 0.96, Y: 0.37},
		SubLangs:      badgeCfg{X: 0.96, Y: 0.45},
		Status:        badgeCfg{X: 0.04, Y: 0.13},
		Episodes:      badgeCfg{X: 0.96, Y: 0.95},
		New:           badgeCfg{X: 0.50, Y: 0.21},
		HDR:           badgeCfg{X: 0.50, Y: 0.95},
		Streaming:     badgeCfg{X: 0.04, Y: 0.95},
		Network:       badgeCfg{X: 0.04, Y: 0.88},
		Studio:        badgeCfg{X: 0.04, Y: 0.81},
		Trending:      badgeCfg{X: 0.50, Y: 0.29},
		Popular:       badgeCfg{X: 0.50, Y: 0.37},
		OscarWin:      badgeCfg{X: 0.92, Y: 0.95},
		OscarNom:      badgeCfg{X: 0.96, Y: 0.74},
		Emmy:          badgeCfg{X: 0.92, Y: 0.95},
		Top250:        badgeCfg{X: 0.92, Y: 0.95},
	}
}

func (l layout) any() bool {
	for _, b := range l.all() {
		if b.On {
			return true
		}
	}
	return false
}

func clamp01(v float64) float64 {
	if !(v > 0) { // also catches NaN
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func (l layout) clean() layout {
	for _, b := range l.all() {
		b.X, b.Y = clamp01(b.X), clamp01(b.Y)
	}
	return l
}

// saved is what the plugin remembers between runs, kept in its data folder.
type saved struct {
	Layout layout `json:"layout"`
	// Auto is automatic mode: every title gets a poster and badges on its own.
	Auto bool `json:"auto"`
	// Textless puts posters with no title or other words on them first.
	Textless bool `json:"textless"`
	// SeasonTextless does the same for season posters. It is its own choice,
	// because a season poster with no words no longer says which season it is.
	SeasonTextless bool `json:"season_textless,omitempty"`
	// Choices holds the picture picked for each title, by title id, so a
	// poster can be drawn again when the badges or the file change.
	Choices map[string]choice `json:"choices"`
	// Collections holds the pictures picked for Plex collections, by Plex's id.
	Collections map[string]collPick `json:"collections,omitempty"`
	// Awards holds what OMDb said about a title's awards, by IMDb id.
	Awards map[string]award `json:"awards,omitempty"`
	// AutoColl is the automatic collections: which sets are on, and which
	// collections in Plex this plugin made.
	AutoColl autoCfg `json:"auto_collections"`
}

type choice struct {
	Poster   string `json:"poster,omitempty"`
	Backdrop string `json:"backdrop,omitempty"`
	// Auto is set when automatic mode picked the poster, not a person.
	Auto bool `json:"auto,omitempty"`
	// Sig says what the poster in HolyArrs was drawn from (see signature).
	Sig string `json:"sig,omitempty"`
	// Pref is what an automatic pick was made under (language, no-title).
	Pref string `json:"pref,omitempty"`
	// PlexSig is Sig for the copy of the poster sent to Plex.
	PlexSig string `json:"plex_sig,omitempty"`
	// PlexMark is the address Plex shows that poster under. Plex gives a
	// poster a new address when it changes, so a poster Plex swaps on its
	// own is noticed. Empty when not known yet.
	PlexMark string `json:"plex_mark,omitempty"`
	// Adopt is set on a poster brought over from the Postarr app. Plex has it
	// already, so Plex's copy is left as it is until something about it changes.
	Adopt bool `json:"adopt,omitempty"`
	// Sent is Sig for the copy of the poster sent to each other media server
	// (Emby, Jellyfin), by the server's id.
	Sent map[string]string `json:"sent,omitempty"`
	// BackSent is the background each other media server (Emby, Jellyfin)
	// was given, by the server's id, so one set up after the background was
	// picked still gets it. It is kept under a new name since backgrounds
	// are put first there: ones sent before, which Jellyfin put last, go once more.
	BackSent map[string]string `json:"back_first,omitempty"`
	// Hub is the name HolyArrs filed the poster sent from here under, so a
	// poster HolyArrs swaps on its own (when it refreshes a title) is noticed.
	// Empty when not known yet; "-" when HolyArrs doesn't say.
	Hub string `json:"hub,omitempty"`
	// PlexOwn is a poster of its own for one version of the title in Plex,
	// by the Plex item's ratingKey, for a title in Plex more than once (an HD
	// and a 4K library). Only Plex keeps a poster per version; HolyArrs,
	// Emby and Jellyfin have Poster.
	PlexOwn map[string]string `json:"plex_own,omitempty"`
	// Seasons are the season posters sent to the media servers, by season number.
	Seasons map[string]seasonPick `json:"seasons,omitempty"`
}

// seasonPick is one season's poster. File is "-" when TMDB has none.
type seasonPick struct {
	File string `json:"file,omitempty"`
	// Hand is set when the owner picked this poster; automatic mode keeps it.
	Hand bool   `json:"hand,omitempty"`
	Pref string `json:"pref,omitempty"`
	// Sig says what the copy in Plex was drawn from.
	Sig string `json:"sig,omitempty"`
	// Adopt is set on a season poster brought over from the Postarr app: Plex has it already.
	Adopt bool `json:"adopt,omitempty"`
	// Sent is Sig for the copy sent to each other media server, by the server's id.
	Sent map[string]string `json:"sent,omitempty"`
}

type store struct {
	mu   sync.Mutex
	path string
	s    saved
}

func openStore(dir string) *store {
	st := &store{s: saved{Layout: defaultLayout(), Choices: map[string]choice{}}}
	if dir == "" {
		return st
	}
	st.path = filepath.Join(dir, "postarr.json")
	if b, err := os.ReadFile(st.path); err == nil {
		var s saved
		s.Layout = defaultLayout()
		if json.Unmarshal(b, &s) == nil {
			if s.Choices == nil {
				s.Choices = map[string]choice{}
			}
			s.Layout = s.Layout.clean()
			st.s = s
		}
	}
	return st
}

// write saves to a new file first, so a stop half way never leaves a broken one.
func (st *store) write() {
	if st.path == "" {
		return
	}
	b, err := json.Marshal(st.s)
	if err != nil {
		return
	}
	tmp := st.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, st.path)
	}
}

// change alters what is kept in one go, and saves it.
func (st *store) change(f func(*saved)) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.s.Choices == nil {
		st.s.Choices = map[string]choice{}
	}
	f(&st.s)
	st.s.Layout = st.s.Layout.clean()
	st.write()
}

func (st *store) layout() layout {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.s.Layout
}

func (st *store) setLayout(l layout) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.s.Layout = l.clean()
	st.write()
}

func (st *store) setSeason(titleID int64, season int, p seasonPick) {
	st.mu.Lock()
	defer st.mu.Unlock()
	k := strconv.FormatInt(titleID, 10)
	c := st.s.Choices[k]
	if c.Seasons == nil {
		c.Seasons = map[string]seasonPick{}
	}
	c.Seasons[strconv.Itoa(season)] = p
	st.s.Choices[k] = c
	st.write()
}

func (st *store) choose(titleID int64, art, file string, auto bool, sig, plexSig string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	k := strconv.FormatInt(titleID, 10)
	c := st.s.Choices[k]
	if art == "backdrop" {
		c.Backdrop = file
	} else {
		c.Poster, c.Auto, c.Sig, c.PlexSig, c.Adopt = file, auto, sig, plexSig, false
	}
	st.s.Choices[k] = c
	st.write()
}

// setSent notes which poster a media server other than Plex now has.
func (st *store) setSent(titleID int64, server, sig string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	k := strconv.FormatInt(titleID, 10)
	c := st.s.Choices[k]
	// A new map each time: the old one may be in a copy someone is reading.
	sent := map[string]string{server: sig}
	for s, v := range c.Sent {
		if s != server {
			sent[s] = v
		}
	}
	c.Sent = sent
	st.s.Choices[k] = c
	st.write()
}

// setBackSent notes which background a media server other than Plex now has.
func (st *store) setBackSent(titleID int64, server, file string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	k := strconv.FormatInt(titleID, 10)
	c := st.s.Choices[k]
	sent := map[string]string{server: file}
	for s, v := range c.BackSent {
		if s != server {
			sent[s] = v
		}
	}
	c.BackSent = sent
	st.s.Choices[k] = c
	st.write()
}

// setPlexOwn gives one version of a title in Plex a poster of its own, or,
// with file "", gives it back the title's poster.
func (st *store) setPlexOwn(titleID int64, key, file string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	k := strconv.FormatInt(titleID, 10)
	c := st.s.Choices[k]
	own := map[string]string{}
	for v, f := range c.PlexOwn {
		if v != key {
			own[v] = f
		}
	}
	if file != "" {
		own[key] = file
	}
	if len(own) == 0 {
		own = nil
	}
	c.PlexOwn = own
	st.s.Choices[k] = c
	st.write()
}

// setPlexMark notes the address Plex shows a title's poster under.
func (st *store) setPlexMark(titleID int64, mark string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	k := strconv.FormatInt(titleID, 10)
	c := st.s.Choices[k]
	c.PlexMark = mark
	st.s.Choices[k] = c
	st.write()
}

// setHub notes the name HolyArrs filed a title's poster under.
func (st *store) setHub(titleID int64, name string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	k := strconv.FormatInt(titleID, 10)
	c := st.s.Choices[k]
	c.Hub = name
	st.s.Choices[k] = c
	st.write()
}

func (st *store) setPref(titleID int64, pref string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	k := strconv.FormatInt(titleID, 10)
	c := st.s.Choices[k]
	c.Pref = pref
	st.s.Choices[k] = c
	st.write()
}

// release hands a title back to automatic mode: its hand-picked poster is forgotten.
func (st *store) release(titleID int64) {
	st.mu.Lock()
	defer st.mu.Unlock()
	k := strconv.FormatInt(titleID, 10)
	c := st.s.Choices[k]
	c.Poster, c.Auto, c.Sig, c.Pref, c.PlexSig, c.Adopt, c.Sent, c.Hub = "", false, "", "", "", false, nil, ""
	st.s.Choices[k] = c
	st.write()
}

func (st *store) auto() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.s.Auto
}

func (st *store) setAuto(on bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.s.Auto = on
	st.write()
}

// counts says how many posters were picked by hand and how many automatically.
func (st *store) counts() (hand, auto int) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, c := range st.s.Choices {
		switch {
		case c.Poster == "":
		case c.Auto:
			auto++
		default:
			hand++
		}
	}
	return
}

func (st *store) chosen(titleID int64) choice {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.s.Choices[strconv.FormatInt(titleID, 10)]
}

func (st *store) textless() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.s.Textless
}

func (st *store) setTextless(on bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.s.Textless = on
	st.write()
}

func (st *store) seasonTextless() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.s.SeasonTextless
}

func (st *store) setSeasonTextless(on bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.s.SeasonTextless = on
	st.write()
}

// collPick is what was picked for one Plex collection.
type collPick struct {
	Poster   string `json:"poster,omitempty"`
	Backdrop string `json:"backdrop,omitempty"`
	TMDB     int64  `json:"tmdb,omitempty"` // the TMDB film series it was matched to
}

func (st *store) coll(key string) collPick {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.s.Collections[key]
}

func (st *store) setColl(key string, c collPick) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.s.Collections == nil {
		st.s.Collections = map[string]collPick{}
	}
	st.s.Collections[key] = c
	st.write()
}

// award is a title's big awards, and when OMDb was asked.
type award struct {
	Oscar   bool  `json:"oscar,omitempty"`
	Nominee bool  `json:"nominee,omitempty"`
	Emmy    bool  `json:"emmy,omitempty"`
	At      int64 `json:"at"`
}

func (st *store) award(imdb string) (award, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	w, ok := st.s.Awards[imdb]
	return w, ok
}

func (st *store) setAward(imdb string, w award) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.s.Awards == nil {
		st.s.Awards = map[string]award{}
	}
	st.s.Awards[imdb] = w
	st.write()
}
