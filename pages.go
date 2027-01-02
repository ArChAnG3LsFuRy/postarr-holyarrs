package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A plugin page runs in a locked frame. It can't call anything, and it can't
// even load a second file (a stylesheet, a script, a picture): HolyArrs only
// lets the frame open whole pages. So every view is one complete page with
// its styles, script, data and pictures inside it, and the page moves on by
// opening another address, which the plugin builds on the spot:
//
//	index.html                         the library
//	choose.html?title_id=<n>&kind=<k>   from a title's More menu in HolyArrs:
//	                                    the page reads the title from its own
//	                                    address (HolyArrs keeps that part from
//	                                    the plugin) and opens its picker
//	pick~<title>~<poster|backdrop>.html     the pictures to choose from
//	apply~<title>~<kind>~<file>.html        save one, then show the result
//	                                        (kind v<Plex item>: the poster of one
//	                                        version of the title, Plex only)
//	same~<title>~<Plex item>.html           that version back to the title's poster
//	wait~<job>~<n>.html                     a save that is still going
//	textless~<0|1>~<title>.html             posters without words first, or not
//	auto.html, auto~on|off|run.html         automatic mode
//	auto~r<n>.html                          the same, reloaded while a check runs
//	release~<title>.html                    let automatic mode pick this one
//	badges.html                             where the badges go
//	layout~<the new layout>.html            save that, then show it
var (
	//go:embed web/page.html
	pageHTML string
	//go:embed web/app.css
	pageCSS string
	//go:embed web/app.js
	pageJS string
)

var pagePath = regexp.MustCompile(`^(index|choose|pick|apply|same|wait|badges|layout|textless|auto|release|clist|cpick|capply|acoll|acsave|acrun|import|imprun)((?:~[A-Za-z0-9._-]+)*)\.html$`)

// HolyArrs refuses an answer much over a megabyte, and a page carries its
// pictures inside it, so a page shows a few at a time and keeps to a budget.
const (
	thumbsPerPage = 20
	thumbBudget   = 520 << 10
)

// HolyArrs waits 10 seconds for a page; everything on one finishes before
// that. (A variable, so a test need not wait as long.)
var pageTime = 8 * time.Second

func (a *app) pageFile(ctx context.Context, j job) ([]byte, error) {
	var p struct {
		Path string `json:"path"`
	}
	if j.Op != "file" || json.Unmarshal(j.Payload, &p) != nil {
		return nil, errors.New("not a file request")
	}
	m := pagePath.FindStringSubmatch(p.Path)
	if m == nil {
		return nil, errors.New("no such page")
	}
	var args []string
	if m[2] != "" {
		args = strings.Split(m[2][1:], "~")
	}
	c, cancel := context.WithTimeout(ctx, pageTime)
	defer cancel()
	data := a.view(c, m[1], args)
	data["version"] = version
	return render(data), nil
}

func render(data map[string]any) []byte {
	// encoding/json writes <, > and & as \u codes, so the data can sit inside a script tag.
	js, _ := json.Marshal(data)
	out := strings.Replace(pageHTML, "/*CSS*/", pageCSS, 1)
	out = strings.Replace(out, "/*DATA*/", "window.DATA="+string(js)+";", 1)
	out = strings.Replace(out, "/*JS*/", pageJS, 1)
	return []byte(out)
}

func fail(view string, err error) map[string]any {
	return map[string]any{"view": view, "error": err.Error()}
}

func (a *app) view(ctx context.Context, name string, args []string) map[string]any {
	switch name {
	case "index":
		ts, err := a.hub.titles(ctx)
		if err != nil {
			return fail("list", err)
		}
		return map[string]any{"view": "list", "titles": ts, "has_key": a.tmdb.key != ""}

	case "choose":
		// Only the page can see which title; it moves on to the picker at once.
		return map[string]any{"view": "choose"}

	case "pick":
		if (len(args) != 2 && len(args) != 3) || !artOK(args[1]) {
			return fail("list", errors.New("that page does not exist"))
		}
		id, _ := strconv.ParseInt(args[0], 10, 64)
		from := 0
		if len(args) == 3 {
			from, _ = strconv.Atoi(args[2])
		}
		return a.pickView(ctx, id, args[1], "", "", from)

	case "apply":
		if len(args) != 3 || !artOK(args[1]) || !picOK(args[2]) {
			return fail("list", errors.New("that page does not exist"))
		}
		id, _ := strconv.ParseInt(args[0], 10, 64)
		if id <= 0 {
			return fail("list", errors.New("that page does not exist"))
		}
		ref, ok := a.resolve(args[2])
		if !ok {
			return a.pickView(ctx, id, args[1], "", "That picture is no longer listed. Pick it again.", 0)
		}
		key, st := a.startJob(id, args[1], ref, false)
		return a.waitView(ctx, key, st, 0)

	case "same":
		if len(args) != 2 || !plexItemID.MatchString(args[1]) {
			return fail("list", errors.New("that page does not exist"))
		}
		id, _ := strconv.ParseInt(args[0], 10, 64)
		if id <= 0 {
			return fail("list", errors.New("that page does not exist"))
		}
		key, st := a.startJob(id, "v"+args[1], "", false)
		return a.waitView(ctx, key, st, 0)

	case "textless":
		if len(args) != 2 || (args[0] != "0" && args[0] != "1") {
			return fail("list", errors.New("that page does not exist"))
		}
		a.st.setTextless(args[0] == "1")
		if a.st.auto() {
			a.startSync(nil) // automatic picks follow the new choice
		}
		id, _ := strconv.ParseInt(args[1], 10, 64)
		return a.pickView(ctx, id, "poster", "", "", 0)

	case "auto":
		if len(args) == 1 {
			switch args[0] {
			case "on":
				a.st.setAuto(true)
				a.startSync(nil)
			case "off":
				a.st.setAuto(false)
			case "run":
				a.startSync(nil)
			case "titles", "notitles":
				a.st.setTextless(args[0] == "notitles")
				if a.st.auto() {
					a.startSync(nil)
				}
			case "seasontitles", "seasonnotitles":
				a.st.setSeasonTextless(args[0] == "seasonnotitles")
				if a.st.auto() {
					a.startSync(nil)
				}
			}
		}
		tested := len(args) == 1 && args[0] == "plex"
		hand, auto := a.st.counts()
		out := map[string]any{"view": "auto", "on": a.st.auto(), "run": a.run(), "hand": hand, "auto": auto,
			"textless": a.st.textless(), "season_textless": a.st.seasonTextless(), "every": int(a.every / time.Minute), "has_key": a.tmdb.key != "", "plex_on": a.plex.on()}
		// All are asked at once, so one that never answers can't use up the
		// time the others have. The test button asks them afresh; otherwise the
		// last answer will do.
		var wg sync.WaitGroup
		also := func(f func()) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				f()
			}()
		}
		titles := sync.OnceValues(func() ([]title, error) { return a.hub.titles(ctx) })
		// found counts HolyArrs' movies and shows, and how many of them a server
		// has: those are the ones posters can go to.
		found := func(find func(context.Context, title) (string, error)) (all, has int, ok bool) {
			ts, err := titles()
			if err != nil {
				return 0, 0, false
			}
			for _, t := range ts {
				if t.Kind != "movie" && t.Kind != "show" {
					continue
				}
				all++
				if k, _ := find(ctx, t); k != "" {
					has++
				}
			}
			return all, has, true
		}
		var sources []map[string]any
		if tested {
			also(func() { sources = a.checkSources(ctx) })
		}
		plexRow := map[string]any{}
		if a.plex.on() {
			also(func() {
				err := a.plex.load(ctx, tested)
				plexRow["plex_titles"], plexRow["plex_problem"] = a.plex.state()
				if tested && err == nil {
					plexRow["plex_tested"] = true
					if all, has, ok := found(a.plex.find); ok {
						plexRow["plex_all"], plexRow["plex_found"] = all, has
					}
				}
			})
		} else if tested {
			plexRow["plex_problem"] = "Fill in both the Plex address and the Plex token in the plugin's settings first."
		}
		// Emby and Jellyfin: one row each that is set up, with how it is doing.
		servers := a.serversOn()
		rows := make([]map[string]any, len(servers))
		for i, s := range servers {
			also(func() {
				err := s.load(ctx, tested)
				n, problem := s.state()
				rows[i] = map[string]any{"name": s.label(), "titles": n, "problem": problem}
				if tested && err == nil {
					rows[i]["tested"] = true
					if all, has, ok := found(s.find); ok {
						rows[i]["all"], rows[i]["found"] = all, has
					}
				}
			})
		}
		wg.Wait()
		if tested {
			out["sources"] = sources
		}
		for k, v := range plexRow {
			out[k] = v
		}
		out["servers"] = rows
		out["feed"] = activity.recent(60)
		return out

	case "release":
		if len(args) != 1 && len(args) != 2 {
			return fail("list", errors.New("that page does not exist"))
		}
		id, _ := strconv.ParseInt(args[0], 10, 64)
		t, err := a.hub.one(ctx, id)
		if err != nil {
			return fail("list", err)
		}
		if len(args) == 2 {
			// One season goes back to Postarr's own choice.
			n, ok := seasonOf(args[1])
			if !ok {
				return fail("list", errors.New("that page does not exist"))
			}
			best, err := a.tmdb.seasonPoster(ctx, t.TMDB, n, a.st.seasonTextless())
			if err == nil && best == "" {
				err = errors.New("TMDB has no poster for this season")
			}
			if err != nil {
				return a.pickView(ctx, id, args[1], "", err.Error(), 0)
			}
			key, st := a.startJob(id, args[1], best, true)
			return a.waitView(ctx, key, st, 0)
		}
		a.st.release(id)
		best, err := a.bestPoster(ctx, t)
		if err != nil {
			return a.pickView(ctx, id, "poster", "", err.Error(), 0)
		}
		a.st.setPref(id, a.prefKey())
		key, st := a.startJob(id, "poster", best, true)
		return a.waitView(ctx, key, st, 0)

	case "clist":
		out := map[string]any{"view": "clist", "plex_on": a.plex.on()}
		if !a.plex.on() {
			return out
		}
		cs, err := a.plex.collections(ctx)
		if err != nil {
			out["error"] = err.Error()
			return out
		}
		out["collections"] = cs
		return out

	case "cpick":
		if (len(args) != 2 && len(args) != 3) || !collKey.MatchString(args[0]) || (args[1] != "poster" && args[1] != "backdrop") {
			return fail("list", errors.New("that page does not exist"))
		}
		from := 0
		if len(args) == 3 {
			from, _ = strconv.Atoi(args[2])
		}
		return a.collView(ctx, args[0], args[1], "", "", from)

	case "capply":
		if len(args) != 3 || !collKey.MatchString(args[0]) || (args[1] != "poster" && args[1] != "backdrop") || !tmdbFile.MatchString(args[2]) {
			return fail("list", errors.New("that page does not exist"))
		}
		key, st := a.startCollJob(args[0], args[1], args[2])
		return a.waitView(ctx, key, st, 0)

	case "import":
		return a.importView(ctx, importWhat{true, true, true}, false)

	case "imprun":
		// imprun~<artwork><badges><collections>, each 1 or 0
		if len(args) != 1 || len(args[0]) != 3 || strings.Trim(args[0], "01") != "" {
			return fail("list", errors.New("that page does not exist"))
		}
		return a.importView(ctx, importWhat{args[0][0] == '1', args[0][1] == '1', args[0][2] == '1'}, true)

	case "acoll":
		return a.acView(false, "")

	case "acsave":
		// acsave~<one "on.min" per set, in order>~<keep>~<x + the followed lists>
		if len(args) != 3 || !strings.HasPrefix(args[2], "x") {
			return fail("list", errors.New("that page does not exist"))
		}
		in := autoCfg{Keep: args[1] == "1", Sets: map[string]setCfg{}}
		parts := strings.Split(args[0], "_")
		for i, d := range setDefs {
			if i >= len(parts) {
				break
			}
			on, mn, _ := strings.Cut(parts[i], ".")
			n, _ := strconv.Atoi(mn)
			in.Sets[d.Key] = setCfg{On: on == "1", Min: n}
		}
		if raw, err := base64.RawURLEncoding.DecodeString(args[2][1:]); err != nil || (len(raw) > 0 && json.Unmarshal(raw, &in.Lists) != nil) {
			return a.acView(false, "Could not read your choices.")
		}
		in, refused := cleanAutoCfg(in)
		a.st.changeAutoColl(func(c *autoCfg) {
			if !sameChoices(*c, in) {
				c.Pending = true
				acForget()
			}
			c.Sets, c.Lists, c.Keep = in.Sets, in.Lists, in.Keep
		})
		problem := ""
		if len(refused) > 0 {
			var lost []string
			for _, l := range refused {
				lost = append(lost, "“"+l.Name+"” ("+l.Why+")")
			}
			problem = "Not saved: " + strings.Join(lost, ", ") + "."
		}
		out := a.acView(true, problem)
		out["refused"] = refused // to be put right, and not typed again
		return out

	case "acrun":
		if len(args) != 1 || (args[0] != "preview" && args[0] != "apply") {
			return fail("list", errors.New("that page does not exist"))
		}
		if !a.plex.on() {
			return a.acView(false, "Add your Plex address and token in the plugin's settings first.")
		}
		apply := args[0] == "apply"
		if job := acGet(); apply && !job.Running {
			if !job.previewed() {
				return a.acView(false, "Press Preview changes first: Apply to Plex does what the last preview shows.")
			}
			a.st.changeAutoColl(func(c *autoCfg) { c.Pending = false })
		}
		a.startAC(apply)
		return a.acView(false, "")

	case "badges":
		return a.badgesView(ctx, false, "")

	case "layout":
		if len(args) != 1 {
			return fail("list", errors.New("that page does not exist"))
		}
		raw, err := base64.RawURLEncoding.DecodeString(args[0])
		l := defaultLayout()
		if err != nil || json.Unmarshal(raw, &l) != nil {
			return a.badgesView(ctx, false, "Could not read the new layout.")
		}
		a.st.setLayout(l)
		v := a.badgesView(ctx, true, "")
		v["redrawing"] = a.startSync(nil)
		return v

	case "wait":
		if len(args) != 2 {
			return fail("list", errors.New("that page does not exist"))
		}
		a.mu.Lock()
		st := a.jobs[args[0]]
		a.mu.Unlock()
		if st == nil {
			return fail("list", errors.New("that save is no longer known; pick the picture again"))
		}
		n, _ := strconv.Atoi(args[1])
		return a.waitView(ctx, args[0], st, n)
	}
	return fail("list", errors.New("that page does not exist"))
}

func artOK(s string) bool {
	_, season := seasonOf(s)
	_, version := versionOf(s)
	return s == "poster" || s == "backdrop" || season || version
}

var plexItemID = regexp.MustCompile(`^[0-9]{1,12}$`)

// versionOf reads the Plex item out of "v12345", the poster of one version
// of a title in Plex; ok is false for anything else.
func versionOf(art string) (string, bool) {
	if len(art) < 2 || art[0] != 'v' || !plexItemID.MatchString(art[1:]) {
		return "", false
	}
	return art[1:], true
}

// plexVersions lists, for a title in Plex more than once, the choice of
// version on its poster page: all of them, then each by its Plex library.
// Nothing for a title in Plex once or not at all.
func (a *app) plexVersions(ctx context.Context, t title, c choice) []map[string]any {
	if !a.plex.on() {
		return nil
	}
	pc, stop := context.WithTimeout(ctx, 4*time.Second)
	keys, err := a.plex.findAll(pc, t)
	stop()
	if err != nil || len(keys) < 2 {
		return nil
	}
	out := []map[string]any{{"art": "poster", "label": "All versions"}}
	seen := map[string]int{}
	for _, key := range keys {
		label := a.plex.libraryOf(key)
		if label == "" {
			label = "Plex item " + key
		}
		if seen[label]++; seen[label] > 1 {
			label += " (" + strconv.Itoa(seen[label]) + ")"
		}
		out = append(out, map[string]any{"art": "v" + key, "label": label, "own": c.PlexOwn[key] != ""})
	}
	return out
}

// pickView lists a title's pictures with small copies of them inside the page.
func (a *app) pickView(ctx context.Context, id int64, art, saved, problem string, from int) map[string]any {
	out := map[string]any{"view": "pick", "art": art, "saved": saved, "textless": a.st.textless(), "auto_on": a.st.auto()}
	season, isSeason := seasonOf(art)
	version, isVersion := versionOf(art)
	c := a.st.chosen(id)
	if isVersion {
		out["plex_version"] = version
		if f := c.PlexOwn[version]; f != "" {
			out["own"] = true
			if saved == "" {
				saved = picID(f)
				out["current"] = saved
			}
		} else if saved == "" && c.Poster != "" {
			out["current"] = picID(c.Poster) // the title's poster, which this version has
		}
	} else if isSeason {
		out["season"] = season
		if p := c.Seasons[strconv.Itoa(season)]; p.File != "" && p.File != "-" {
			out["by_hand"] = p.Hand
			if saved == "" {
				saved = picID(p.File)
				out["current"] = saved
			}
		}
	} else if c.Poster != "" {
		out["by_hand"] = !c.Auto
		if saved == "" && art == "poster" {
			saved = picID(c.Poster)
			out["current"] = saved
		}
	}
	if problem != "" {
		out["error"] = problem
	}
	t, err := a.hub.one(ctx, id)
	if err != nil {
		out["error"] = err.Error()
		out["title"] = title{ID: id}
		return out
	}
	out["title"] = t
	if t.TMDB == 0 {
		out["error"] = "This title has no TMDB match in HolyArrs, so there is nothing to choose from."
		return out
	}
	// A title in Plex more than once can have a poster for each version there.
	if art == "poster" || isVersion {
		if vs := a.plexVersions(ctx, t, c); vs != nil {
			out["plex_versions"] = vs
		} else if isVersion {
			out["error"] = "Plex no longer has this title more than once, so it has one poster for all versions."
			return out
		}
		if isVersion && c.Poster == "" {
			out["error"] = "Pick a poster for all versions first; then a version in Plex can have one of its own."
			return out
		}
	}
	// A show's seasons, as the media servers have them, each get a tab of their own.
	if t.Kind != "movie" && a.seasonServers() {
		// The servers get a few seconds; the page must not be held up by them.
		pc, stop := context.WithTimeout(ctx, 4*time.Second)
		ss, err := a.seasonItems(pc, t)
		stop()
		if err == nil {
			nums := make([]int, 0, len(ss))
			for n := range ss {
				nums = append(nums, n)
			}
			sort.Ints(nums)
			out["seasons"] = nums
		} else if isSeason {
			out["error"] = "Your media server could not be asked for this show's seasons. Try again in a moment. (" + err.Error() + ")"
			return out
		}
	}
	if isSeason && !a.seasonServers() {
		out["error"] = "Season posters go to your media server (Plex, Emby or Jellyfin), not to HolyArrs. Add its address and key in the plugin's settings first."
		return out
	}
	kind := art
	if isVersion {
		kind = "poster"
	}
	cs, err := a.candidates(ctx, t, kind)
	if err != nil {
		out["error"] = err.Error()
		return out
	}
	return a.fill(ctx, out, cs, saved, kind, from)
}

// fill puts one page of pictures, with small copies of them, into a view.
func (a *app) fill(ctx context.Context, out map[string]any, cs []candidate, saved, art string, from int) map[string]any {
	// The picture just saved leads the first page, so it is seen as in use.
	if saved != "" {
		for i, c := range cs {
			if c.File == saved {
				cs = append([]candidate{c}, append(cs[:i:i], cs[i+1:]...)...)
				break
			}
		}
	}
	if from < 0 || from >= len(cs) {
		from = 0
	}
	total := len(cs)
	cs = cs[from:]
	if len(cs) > thumbsPerPage {
		cs = cs[:thumbsPerPage]
	}
	size := "w185"
	if art == "backdrop" {
		size = "w300"
	}
	// Fetch the small copies side by side, and stop a little before HolyArrs
	// gives up on the page. Ones that did not arrive are in the cache next time.
	type shown struct {
		candidate
		Img string `json:"img,omitempty"`
	}
	rows := make([]shown, len(cs))
	var wg sync.WaitGroup
	gate := make(chan struct{}, 10)
	for i, c := range cs {
		rows[i].candidate = c
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case gate <- struct{}{}:
				defer func() { <-gate }()
			case <-ctx.Done():
				return
			}
			if b, err := a.thumb(ctx, size, c.File); err == nil {
				mime := "image/jpeg"
				if bytes.HasPrefix(b, []byte("\x89PNG")) {
					mime = "image/png"
				}
				rows[i].Img = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(b)
			}
		}()
	}
	wg.Wait()
	// Keep to the budget: what does not fit waits for the next page.
	used := 0
	for i := range rows {
		used += len(rows[i].Img)
		if used > thumbBudget*4/3 && i > 0 {
			rows = rows[:i]
			break
		}
	}
	out["candidates"] = rows
	out["from"] = from
	if next := from + len(rows); next < total {
		out["next"] = next
	}
	return out
}

// thumb gets a small TMDB picture, keeping a copy in the data folder.
func (a *app) thumb(ctx context.Context, size, file string) ([]byte, error) {
	if !picOK(file) {
		return nil, errors.New("not a picture")
	}
	// A picture from another source has one small copy, whatever size is asked.
	from := ""
	if !tmdbFile.MatchString(file) {
		a.mu.Lock()
		from = a.pics[file].Thumb
		a.mu.Unlock()
		if from == "" {
			return nil, errors.New("not a picture")
		}
		size = "other"
	}
	var cache string
	if a.data != "" {
		dir := filepath.Join(a.data, "thumbs", size)
		_ = os.MkdirAll(dir, 0o700)
		cache = filepath.Join(dir, file)
		if b, err := os.ReadFile(cache); err == nil && len(b) > 0 {
			return b, nil
		}
	}
	var b []byte
	var err error
	if from != "" {
		b, err = a.more.download(ctx, from, 2<<20)
	} else {
		b, err = a.tmdb.picture(ctx, size, file, 2<<20)
	}
	if err != nil {
		return nil, err
	}
	if cache != "" {
		_ = os.WriteFile(cache, b, 0o600)
	}
	return b, nil
}

// applyJob follows one picture being saved. A save can outlast the time
// HolyArrs waits for a page, so the page comes back to ask how it went.
type applyJob struct {
	Coll    string // a Plex collection's id, when the picture is for one
	TitleID int64
	Art     string
	File    string
	done    chan struct{}
	err     error
	trip    *trip
	missed  string // the media servers that did not get it, in words
}

func (a *app) startJob(titleID int64, art, file string, auto bool) (string, *applyJob) {
	a.mu.Lock()
	a.seq++
	key := strconv.Itoa(a.seq)
	// The page knows a picture by its short name; file is what it is fetched by.
	st := &applyJob{TitleID: titleID, Art: art, File: picID(file), done: make(chan struct{}), trip: &trip{}}
	a.jobs[key] = st
	// Old jobs are dropped so the list can't grow for ever.
	if old := strconv.Itoa(a.seq - 200); a.jobs[old] != nil {
		delete(a.jobs, old)
	}
	a.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(withTrip(a.ctx, st.trip), saveTime)
		defer cancel()
		t, err := a.hub.one(ctx, titleID)
		if err == nil {
			a.lookAgain(ctx, t, art)
			if n, ok := seasonOf(art); ok {
				err = a.drawSeason(ctx, t, n, file, auto)
			} else if v, ok := versionOf(art); ok {
				err = a.drawVersion(ctx, t, v, file)
			} else {
				_, err = a.draw(ctx, t, art, file, auto, true)
			}
		}
		if err == nil {
			st.missed = a.missed(st.trip, art)
		}
		if err != nil {
			log.Printf("title %d: could not save the %s: %v", titleID, art, err)
		}
		st.err = err
		close(st.done)
	}()
	return key, st
}

// waitView waits a few seconds for a save, then shows the result, or a page
// that asks again when it is still going.
func (a *app) waitView(ctx context.Context, key string, st *applyJob, n int) map[string]any {
	select {
	case <-st.done:
		// Leave time to build the picture list again.
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if st.err != nil {
			return a.after(c, st, "", "Could not save: "+st.err.Error())
		}
		return a.after(c, st, st.File, "")
	case <-time.After(4 * time.Second):
	case <-ctx.Done():
	}
	if n > 30 {
		return a.after(ctx, st, "", "Could not save: it took too long.")
	}
	return map[string]any{"view": "wait", "next": "wait~" + key + "~" + strconv.Itoa(n+1) + ".html"}
}

// The picture the badge page is shown on: something a file could really be.
var sampleQuality = func() quality {
	rt, mc := 92, 74
	aud, tr := 88, 81
	return quality{Resolution: 2160, HDR: []string{"DV", "HDR10"}, Audio: "truehd", Atmos: true, IMDb: 7.8, RT: &rt, Metacritic: &mc, Letterboxd: 3.9, TMDB: 7.4,
		Audience: &aud, Trakt: &tr, Rating: "PG-13", Edition: "extended", Language: "en", Source: "BluRay", Status: "running",
		Runtime: 122, Versions: 2, AudioLangs: 3, SubLangs: 3, Episodes: 8, Added: time.Now(),
		Streaming: "Netflix", Network: "HBO", Studio: "Warner Bros. Pictures", Trending: true, Popular: true, OscarWin: true, OscarNom: true, EmmyWin: true, Top250: true, demo: true}
}()

// badgesView is the page where badges are switched on and dragged into
// place. It carries the badge pictures for the page to move about.
func (a *app) badgesView(ctx context.Context, justSaved bool, problem string) map[string]any {
	lay := a.st.layout()
	out := map[string]any{
		"view": "badges", "layout": lay, "defaults": defaultLayout(), "saved": justSaved,
		"box": boxHeight, "opacity": lay.opacity(), "size": lay.size(), "font": fontSize, "gap": textGap, "tail": textTail, "ribbon": ribbonWidth,
	}
	// Every badge, switched on, as it would look on a title that has everything.
	all := lay
	for _, b := range all.all() {
		b.On = true
	}
	labels := map[string]string{"resolution": "Resolution and HDR", "audio": "Audio", "imdb": "IMDb rating", "rt": "Rotten Tomatoes", "metacritic": "Metacritic", "letterboxd": "Letterboxd", "tmdb": "TMDB score",
		"audience": "RT audience score", "trakt": "Trakt rating", "content_rating": "Content rating", "edition": "Edition (extended, director's cut...)",
		"language": "Original language", "source": "Source (BluRay, WEB-DL...)", "runtime": "Runtime (movies)", "versions": "More than one version",
		"audio_langs": "Dual or multi audio", "sub_langs": "Dual or multi subtitles", "status": "Show status", "episodes": "Episode count (shows)", "new": "New (added in the last 14 days)",
		"hdr": "Dynamic range", "streaming": "Streaming service", "network": "Network", "studio": "Studio", "trending": "Trending", "popular": "Popular",
		"oscar_winner": "Oscar winner", "oscar_nominee": "Oscar nominee", "emmy_winner": "Emmy winner", "imdb_top250": "IMDb Top 250"}
	hints := map[string]string{"resolution": "4K-HDR, 1080P, 720P", "audio": "TrueHD, DTS, Dolby, Atmos", "imdb": "IMDb logo and score", "rt": "Critics score",
		"metacritic": "Metacritic logo and score", "letterboxd": "Average out of 5", "tmdb": "TMDB logo and score", "audience": "Rotten Tomatoes audience score",
		"trakt": "Trakt logo and rating", "content_rating": "G, PG, PG-13, R, TV-MA...", "edition": "Read from the file name", "language": "Flag for the original language",
		"source": "REMUX, BluRay, WEB, HDTV, DVD", "runtime": "Movie length, e.g. 2h 12m", "versions": "When a movie has more than one file",
		"audio_langs": "2 or 3+ audio languages", "sub_langs": "2 or 3+ subtitle languages", "status": "Returning, Ended, Cancelled", "episodes": "Episodes with a file",
		"new": "Goes away after 14 days", "hdr": "HDR, DV, HDR10+ on its own", "streaming": "Netflix, Disney+, Max, Prime (US)", "network": "TV network logo",
		"studio": "Production studio logo", "trending": "Trending on TMDB this week", "popular": "Popular on TMDB",
		"oscar_winner": "Corner ribbon (needs an OMDb key)", "oscar_nominee": "Text badge (needs an OMDb key)", "emmy_winner": "Corner ribbon (needs an OMDb key)", "imdb_top250": "Corner ribbon (needs an MDBList key)"}
	var list []map[string]any
	for _, b := range plan(sampleQuality, all) {
		row := map[string]any{"name": b.name, "label": labels[b.name], "inside": b.inside, "text": b.text, "hint": hints[b.name], "ribbon": b.ribbon}
		if b.im != nil {
			var buf bytes.Buffer
			_ = png.Encode(&buf, b.im)
			row["img"] = "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
		}
		list = append(list, row)
	}
	out["badges"] = list
	if problem != "" {
		out["error"] = problem
	}
	// A real poster from the library to try the badges on, when there is one.
	if pic := a.samplePoster(ctx); pic != nil {
		out["poster"] = "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(pic)
	}
	return out
}

// samplePoster finds a poster to show the badges on: the top TMDB poster of
// the first title that has one. It is kept, so later visits are quick.
func (a *app) samplePoster(ctx context.Context) []byte {
	var cache string
	if a.data != "" {
		cache = filepath.Join(a.data, "sample.jpg")
		if b, err := os.ReadFile(cache); err == nil && len(b) > 0 {
			return b
		}
	}
	ts, err := a.hub.titles(ctx)
	if err != nil {
		return nil
	}
	for i, t := range ts {
		if t.TMDB == 0 || i > 5 {
			continue
		}
		cs, err := a.tmdb.images(ctx, t.Kind, t.TMDB, "poster", false)
		if err != nil || len(cs) == 0 || !strings.HasSuffix(cs[0].File, ".jpg") {
			continue
		}
		b, err := a.tmdb.picture(ctx, "w500", cs[0].File, 2<<20)
		if err != nil {
			continue
		}
		if cache != "" {
			_ = os.WriteFile(cache, b, 0o600)
		}
		return b
	}
	return nil
}

// after shows the page a save came from, with how it went.
func (a *app) after(ctx context.Context, st *applyJob, saved, problem string) map[string]any {
	if st.Coll != "" {
		return a.collView(ctx, st.Coll, st.Art, saved, problem, 0)
	}
	// A media server that could not be asked isn't waited for again here.
	v := a.pickView(withTrip(ctx, st.trip), st.TitleID, st.Art, saved, problem, 0)
	if _, ok := versionOf(st.Art); ok && saved == "" && problem == "" {
		v["reset"] = true // a version given back the title's poster
	}
	if saved != "" && st.missed != "" {
		v["missed"] = st.missed
	}
	return v
}

var collKey = regexp.MustCompile(`^[0-9]{1,12}$`)

// collTMDB finds the TMDB film series a Plex collection stands for, by asking
// which series its movies belong to. 0 means it is not a film series.
func (a *app) collTMDB(ctx context.Context, key string) (int64, error) {
	if c := a.st.coll(key); c.TMDB > 0 {
		return c.TMDB, nil
	}
	ids, err := a.plex.memberIDs(ctx, key)
	if err != nil {
		return 0, err
	}
	votes := map[int64]int{}
	best := int64(0)
	for i, id := range ids {
		if i == 4 {
			break
		}
		cid, err := a.tmdb.collectionOf(ctx, id)
		if err != nil {
			return 0, err
		}
		if cid > 0 {
			votes[cid]++
			if votes[cid] > votes[best] {
				best = cid
			}
		}
	}
	// Only a find is remembered: what is in a collection changes, and the
	// library may not have been read yet.
	if best > 0 {
		c := a.st.coll(key)
		c.TMDB = best
		a.st.setColl(key, c)
	}
	return best, nil
}

// collView lists the pictures a Plex collection could use.
func (a *app) collView(ctx context.Context, key, art, saved, problem string, from int) map[string]any {
	out := map[string]any{"view": "cpick", "art": art, "saved": saved, "key": key, "name": "Collection"}
	if problem != "" {
		out["error"] = problem
	}
	if !a.plex.on() {
		out["error"] = "Collections live in Plex. Add your Plex address and token in the plugin's settings first."
		return out
	}
	pc, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	if cs, err := a.plex.collections(pc); err == nil {
		for _, c := range cs {
			if c.Key == key {
				out["name"] = c.Name
			}
		}
	}
	c := a.st.coll(key)
	current := c.Poster
	if art == "backdrop" {
		current = c.Backdrop
	}
	if saved == "" && current != "" {
		saved = current
		out["current"] = current
	}
	id, err := a.collTMDB(pc, key)
	if err != nil {
		out["error"] = err.Error()
		return out
	}
	if id == 0 {
		out["none"] = true
		return out
	}
	cs, err := a.tmdb.images(ctx, "collection", id, art, a.st.textless())
	if err != nil {
		out["error"] = err.Error()
		return out
	}
	return a.fill(ctx, out, cs, saved, art, from)
}

// startCollJob sends one picture to a Plex collection in the background.
func (a *app) startCollJob(coll, art, file string) (string, *applyJob) {
	a.mu.Lock()
	a.seq++
	key := strconv.Itoa(a.seq)
	st := &applyJob{Coll: coll, Art: art, File: file, done: make(chan struct{})}
	a.jobs[key] = st
	a.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 90*time.Second)
		defer cancel()
		pic, err := a.tmdb.picture(ctx, "original", file, 20<<20)
		if err == nil {
			// No badges on a collection; this only keeps the picture inside Plex's limits.
			pic, err = addBadges(pic, quality{}, layout{}, false)
		}
		if err == nil {
			_, err = a.plex.upload(ctx, coll, art, pic)
		}
		if err == nil {
			c := a.st.coll(coll)
			if art == "backdrop" {
				c.Backdrop = file
			} else {
				c.Poster = file
			}
			a.st.setColl(coll, c)
			log.Printf("collection %s: new %s sent to Plex", coll, art)
		} else {
			log.Printf("collection %s: could not save the %s: %v", coll, art, err)
		}
		st.err = err
		close(st.done)
	}()
	return key, st
}
