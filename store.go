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
	return []*badgeCfg{&l.Resolution, &l.Audio, &l.IMDb, &l.RT, &l.Metacritic, &l.Letterboxd, &l.TMDB}
}

type layout struct {
	Resolution badgeCfg `json:"resolution"`
	Audio      badgeCfg `json:"audio"`
	IMDb       badgeCfg `json:"imdb"`
	RT         badgeCfg `json:"rt"`
	Metacritic badgeCfg `json:"metacritic"`
	Letterboxd badgeCfg `json:"letterboxd"`
	TMDB       badgeCfg `json:"tmdb"`
	// Opacity is how dark the box behind each badge is, 0 to 100. Nothing
	// set means 78, the same as Postarr.
	Opacity *int `json:"opacity,omitempty"`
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
	}
}

func (l layout) any() bool {
	return l.Resolution.On || l.Audio.On || l.IMDb.On || l.RT.On || l.Metacritic.On || l.Letterboxd.On || l.TMDB.On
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
	// Seasons are the season posters sent to Plex, by season number.
	Seasons map[string]seasonPick `json:"seasons,omitempty"`
}

// seasonPick is one season's poster in Plex. File is "-" when TMDB has none.
type seasonPick struct {
	File string `json:"file,omitempty"`
	// Hand is set when the owner picked this poster; automatic mode keeps it.
	Hand bool   `json:"hand,omitempty"`
	Pref string `json:"pref,omitempty"`
	Sig  string `json:"sig,omitempty"`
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
		c.Poster, c.Auto, c.Sig, c.PlexSig = file, auto, sig, plexSig
	}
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
	c.Poster, c.Auto, c.Sig, c.Pref, c.PlexSig = "", false, "", "", ""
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
