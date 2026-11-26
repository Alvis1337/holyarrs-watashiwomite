package main

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

// App holds the plugin's parts and its kept state.
type App struct {
	cfg  Config
	ha   *HA
	mal  *MAL
	maps *Mappings

	mu    sync.Mutex // guards st
	st    State
	saved chan struct{}

	work     sync.Mutex // one sync, preview or batch at a time
	progress Progress

	libMu sync.Mutex
	lib   *Library
	libAt time.Time

	nonce string // the page's command key, new on every start

	scoreQ    chan int      // MAL ids whose community score to fetch
	thumbWake chan struct{} // a page wants posters

	previewMu sync.Mutex
	preview   *Preview       // the last preview, shown until the next sync
	removal   *removalResult // the last removal check

	metaMu  sync.Mutex
	folders []Folder
	rules   []Rules
	users   []Person
}

// Preview is what a sync would do, written nowhere.
type Preview struct {
	At       time.Time          `json:"at"`
	Entries  []Entry            `json:"entries"`
	Summary  History            `json:"summary"`
	Removing []RemovalCandidate `json:"removing"` // what automatic removal would take out
}

var errBusy = errors.New("another sync or batch is running; wait for it to finish")

func newApp(cfg Config) *App {
	a := &App{cfg: cfg, mal: newMAL(cfg), maps: newMappings(cfg.DataDir), saved: make(chan struct{}, 1),
		nonce: randomText(24), scoreQ: make(chan int, 512), thumbWake: make(chan struct{}, 1)}
	if cfg.Connected() {
		a.ha = newHA(cfg.Target, cfg.Token)
	}
	if err := readJSON(dataPath(cfg.DataDir, "state.json"), &a.st); err != nil {
		a.st = State{}
	}
	a.st.fill()
	return a
}

// update changes the state under its lock and schedules a save.
func (a *App) update(f func(s *State)) {
	a.mu.Lock()
	f(&a.st)
	a.mu.Unlock()
	select {
	case a.saved <- struct{}{}:
	default:
	}
}

func (a *App) view(f func(s *State)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f(&a.st)
}

func (a *App) save() {
	a.mu.Lock()
	err := writeJSON(dataPath(a.cfg.DataDir, "state.json"), a.st)
	a.mu.Unlock()
	if err != nil {
		log.Printf("saving state: %v", err)
	}
}

// saver writes the state at most every two seconds, and once more at stop.
func (a *App) saver(ctx context.Context) {
	for {
		select {
		case <-a.saved:
			a.save()
			sleep(ctx, 2*time.Second)
		case <-ctx.Done():
			a.save()
			return
		}
	}
}

// library is the HolyArrs Library index, read again when older than max.
func (a *App) library(ctx context.Context, max time.Duration) (*Library, error) {
	a.libMu.Lock()
	defer a.libMu.Unlock()
	if a.lib != nil && time.Since(a.libAt) < max {
		return a.lib, nil
	}
	if a.ha == nil {
		return newLibrary(nil), nil
	}
	ts, err := a.ha.Titles(ctx)
	if err != nil {
		if a.lib != nil {
			return a.lib, nil
		}
		return nil, err
	}
	a.lib, a.libAt = newLibrary(ts), time.Now()
	return a.lib, nil
}

func (a *App) forgetLibrary() {
	a.libMu.Lock()
	a.lib = nil
	a.libMu.Unlock()
}

// begin takes the work lock for one run, or says another is going.
func (a *App) begin(kind string) (func(result string), error) {
	if !a.work.TryLock() {
		return nil, errBusy
	}
	a.progress.mu.Lock()
	a.progress.Running, a.progress.Kind, a.progress.Note, a.progress.Done, a.progress.Of = true, kind, "Starting…", 0, 0
	a.progress.Started = time.Now()
	a.progress.mu.Unlock()
	return func(result string) {
		a.progress.mu.Lock()
		a.progress.Running, a.progress.Result = false, result
		a.progress.mu.Unlock()
		a.work.Unlock()
	}, nil
}

// scheduler runs a full sync every SyncEvery, the first a minute after start.
func (a *App) scheduler(ctx context.Context) {
	if a.cfg.SyncEvery <= 0 {
		return
	}
	next := time.Minute
	a.view(func(s *State) {
		if !s.LastSync.IsZero() {
			if d := time.Until(s.LastSync.Add(a.cfg.SyncEvery)); d > next {
				next = d
			}
		}
	})
	for {
		sleep(ctx, next)
		if ctx.Err() != nil {
			return
		}
		if err := a.RunAll(ctx, false); err != nil && !errors.Is(err, errBusy) {
			log.Printf("scheduled sync: %v", err)
		}
		next = a.cfg.SyncEvery
	}
}

// RunAll is a full sync: the owner's list (when signed in), then every linked
// person's. preview only judges the owner's list and writes nothing.
func (a *App) RunAll(ctx context.Context, preview bool) error {
	kind := "sync"
	if preview {
		kind = "preview"
	}
	done, err := a.begin(kind)
	if err != nil {
		return err
	}
	var result string
	defer func() { done(result) }()
	if a.maps.Count() == 0 {
		a.progress.set("Reading the anime-lists mapping…", 0, 0)
		if err := a.maps.Load(ctx); err != nil {
			log.Printf("mapping: %v (matching falls back to names)", err)
		}
	}
	var parts []string
	if a.mal.SignedIn() != "" {
		h, err := a.syncOwner(ctx, preview)
		if err != nil {
			result = "Your list: " + err.Error()
			if !preview {
				a.update(func(s *State) { s.addHistory(History{At: time.Now(), Who: "you", Error: clip(err.Error(), 200)}) })
			}
			return err
		}
		if preview {
			parts = append(parts, plural(h.Added, "title", "titles")+" would be added")
		} else {
			parts = append(parts, plural(h.Added, "added", "added")+", "+plural(h.Synced, "in the Library", "in the Library"))
		}
	} else if preview {
		result = "Sign in to MyAnimeList first."
		return errors.New("not signed in to MAL")
	}
	if !preview {
		var on bool
		a.view(func(s *State) { on = s.Prefs.FamilyOn })
		if on && a.ha != nil {
			n, err := a.syncFamily(ctx)
			if err != nil {
				log.Printf("family sync: %v", err)
				parts = append(parts, "family: "+err.Error())
			} else if n > 0 {
				parts = append(parts, plural(n, "request", "requests")+" for family")
			}
		}
		a.publishWidget(ctx)
		a.previewMu.Lock()
		a.preview = nil
		a.previewMu.Unlock()
	}
	result = joinParts(parts)
	return nil
}
