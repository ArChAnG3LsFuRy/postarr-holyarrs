// Postarr for HolyArrs: pick better posters and backgrounds for the titles in
// a HolyArrs library. It runs as a HolyArrs plugin: one program, no open
// port, talking to HolyArrs with the plugin's own token.
package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const version = "1.0.10"

func main() {
	log.SetFlags(0)
	log.SetOutput(io.MultiWriter(os.Stderr, activity)) // and to the Automatic page's feed
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	target, token := os.Getenv("HOLYARRS_PLUGIN_TARGET"), os.Getenv("HOLYARRS_PLUGIN_TOKEN")
	if target == "" || token == "" {
		log.Print("HolyArrs did not give this plugin its address and token; it needs HolyArrs 1.3.1 or newer")
		<-ctx.Done()
		return
	}
	app := &app{
		hub:  newHub(target, token),
		tmdb: newTMDB(os.Getenv("HOLYARRS_PLUGIN_SETTING_TMDB_API_KEY"), os.Getenv("HOLYARRS_PLUGIN_SETTING_LANGUAGE")),
		data: os.Getenv("HOLYARRS_PLUGIN_DATA"),
		st:   openStore(os.Getenv("HOLYARRS_PLUGIN_DATA")),
		jobs: map[string]*applyJob{},
		ctx:  ctx, pending: map[int64]bool{}, qcache: map[int64]qEntry{},
		more: newExtra(os.Getenv("HOLYARRS_PLUGIN_SETTING_FANART_API_KEY"), os.Getenv("HOLYARRS_PLUGIN_SETTING_TVDB_API_KEY")),
		plex: newPlex(os.Getenv("HOLYARRS_PLUGIN_SETTING_PLEX_URL"), os.Getenv("HOLYARRS_PLUGIN_SETTING_PLEX_TOKEN")),
		servers: []server{
			newEmby(os.Getenv("HOLYARRS_PLUGIN_SETTING_EMBY_URL"), os.Getenv("HOLYARRS_PLUGIN_SETTING_EMBY_API_KEY")),
			newJellyfin(os.Getenv("HOLYARRS_PLUGIN_SETTING_JELLYFIN_URL"), os.Getenv("HOLYARRS_PLUGIN_SETTING_JELLYFIN_API_KEY")),
		},
	}
	// Scan interval in minutes: 30 unless the owner set another, never under 5.
	mins := 30
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("HOLYARRS_PLUGIN_SETTING_SCAN_MINUTES"))); err == nil && n > 0 {
		mins = max(n, 5)
	}
	app.every = time.Duration(mins) * time.Minute
	log.Printf("Postarr %s started; with automatic mode on the library is checked every %d minutes", version, mins)
	if app.plex.on() {
		log.Print("Plex is set up: posters are sent there too")
		// Read Plex's list of titles now, so the first page doesn't have to wait for it.
		go func() {
			c, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			_ = app.plex.load(c, false)
		}()
	}
	for _, s := range app.serversOn() {
		log.Printf("%s is set up: posters are sent there too", s.label())
		go func(s server) {
			c, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			_ = s.load(c, false)
		}(s)
	}
	if app.tmdb.key == "" {
		log.Print("no TMDB API key yet: add one in the plugin's settings to see posters")
	}

	// Tell HolyArrs about the page, and keep telling it: a restart of HolyArrs forgets it.
	go app.keepDeclared(ctx)
	go app.schedule(ctx)
	go app.listen(ctx)

	// A few workers answer the page's file requests side by side. Only two
	// wait for the next one at a time (see hub.idle).
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			app.servePages(ctx)
		}()
	}
	<-ctx.Done()
	log.Print("stopping")
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
}

type app struct {
	more  *extra               // FanArt.tv and TheTVDB
	pics  map[string]candidate // pictures from those, by their short name
	every time.Duration        // time between full looks at the library
	hub   *hub
	tmdb  *tmdb
	data  string
	st    *store

	mu   sync.Mutex
	jobs map[string]*applyJob
	seq  int
	// Automatic mode: the run going on or last finished, whether another
	// full run is wanted after it, and the titles events have named.
	ctx     context.Context
	state   runState
	again   bool
	pending map[int64]bool
	qcache  map[int64]qEntry
	plex    *plex
	servers []server  // Emby and Jellyfin, each used only when it is set up
	hubOnce sync.Once // says once that HolyArrs' poster names can't be read
}

// postarrPages are the pages HolyArrs lists. The second is also an entry in
// the More menu of every movie and show (HolyArrs 1.4.0 and later), which
// opens the poster picker for that title.
func postarrPages(onTitles bool) []map[string]any {
	pages := []map[string]any{{"id": "posters", "title": "Postarr", "file": "index.html"}}
	if onTitles {
		pages = append(pages, map[string]any{"id": "choose", "title": "Choose poster", "file": "choose.html", "on_titles": []string{"movie", "show"}})
	}
	return pages
}

// declarePages sends the page list. A HolyArrs from before 1.4.0 refuses a
// list with a title action (400), so then the list goes again without it.
func (a *app) declarePages(ctx context.Context) error {
	err := a.hub.call(ctx, "PUT", "/api/v1/plugin-hooks/pages", postarrPages(true), nil)
	if hubStatus(err) == http.StatusBadRequest {
		return a.hub.call(ctx, "PUT", "/api/v1/plugin-hooks/pages", postarrPages(false), nil)
	}
	return err
}

func (a *app) keepDeclared(ctx context.Context) {
	wait := 2 * time.Second
	for {
		err := a.declarePages(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("could not add the Postarr page yet: %v", err)
			wait = min(wait*2, time.Minute)
		} else {
			wait = 5 * time.Minute
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// servePages waits for the page's file requests and answers them.
func (a *app) servePages(ctx context.Context) {
	for ctx.Err() == nil {
		j, err := a.hub.nextJob(ctx, "pages")
		if errors.Is(err, errNoWork) {
			continue
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
			continue
		}
		start := time.Now()
		body, ferr := a.pageFile(ctx, j)
		if ferr != nil {
			_ = a.hub.answer(ctx, "pages", j.ID, map[string]any{"status": 404}, "")
			continue
		}
		if err := a.hub.answer(ctx, "pages", j.ID, map[string]any{"status": 200, "body": body}, ""); err != nil && ctx.Err() == nil {
			took := time.Since(start)
			switch {
			case !leftPage(err):
				log.Printf("could not answer a page request: %v", err)
			case took >= pageTime:
				log.Printf("a page was ready after %d seconds, too late for HolyArrs", int(took.Seconds()))
			}
		}
	}
}

// leftPage says whether HolyArrs turned an answer down because nobody waits
// for the page any more: most often someone went on to another page before
// this one was there, which is no fault.
func leftPage(err error) bool {
	return hubStatus(err) == http.StatusNotFound && strings.Contains(err.Error(), "no such job waiting")
}
