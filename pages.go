package main

import (
	"context"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web/*
var webFiles embed.FS

// The plugin page runs in a sandboxed frame that may load only its own files
// (connect-src 'none'). So the page reads its data as a script
// (state/<n>.js) and sends commands the same way: it adds a script tag for
// cmd/<key>/<n>/<name>/<args>.js and the answer calls back into the page.
// The key is new on every start and only written into index.html, which
// HolyArrs hands only to the owner, behind a short-lived address.

type pageAnswer struct {
	Status int    `json:"status"`
	Type   string `json:"type,omitempty"`
	Body   []byte `json:"body,omitempty"`
}

func notFound() pageAnswer { return pageAnswer{Status: 404} }

func (a *App) declarePages(ctx context.Context) {
	pages := []map[string]string{{"id": "dashboard", "title": "Watashiwomite", "file": "index.html"}}
	for ctx.Err() == nil {
		if err := a.ha.DeclarePages(ctx, pages); err == nil {
			return
		} else {
			log.Printf("declaring the page: %v", err)
		}
		sleep(ctx, time.Minute)
	}
}

// pageFile answers one file request of the page.
func (a *App) pageFile(ctx context.Context, appCtx context.Context, j Job) (any, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(j.Payload, &in); err != nil {
		return notFound(), nil
	}
	p := in.Path
	switch {
	case p == "index.html":
		b, err := webFiles.ReadFile("web/index.html")
		if err != nil {
			return notFound(), nil
		}
		return pageAnswer{Status: 200, Body: []byte(strings.ReplaceAll(string(b), "{{KEY}}", a.nonce))}, nil
	case p == "app.js" || p == "app.css" || p == "icon.svg":
		b, err := webFiles.ReadFile("web/" + p)
		if err != nil {
			return notFound(), nil
		}
		return pageAnswer{Status: 200, Body: b}, nil
	case strings.HasPrefix(p, "state/") && strings.HasSuffix(p, ".js"):
		b, err := json.Marshal(a.pageState(ctx))
		if err != nil {
			return nil, err
		}
		return pageAnswer{Status: 200, Body: []byte("window.__wmState(" + string(b) + ");")}, nil
	case strings.HasPrefix(p, "img/"):
		return a.picture(ctx, strings.TrimSuffix(strings.TrimPrefix(p, "img/"), path.Ext(p))), nil
	case strings.HasPrefix(p, "cmd/") && strings.HasSuffix(p, ".js"):
		return a.command(ctx, appCtx, strings.TrimSuffix(strings.TrimPrefix(p, "cmd/"), ".js")), nil
	}
	return notFound(), nil
}

// ---- posters ----

var picMu sync.Mutex

func (a *App) picture(ctx context.Context, idText string) pageAnswer {
	id, err := strconv.Atoi(idText)
	if err != nil || id <= 0 {
		return notFound()
	}
	file := dataPath(a.cfg.DataDir, "img", strconv.Itoa(id)+".jpg")
	if b, err := os.ReadFile(file); err == nil {
		return pageAnswer{Status: 200, Body: b}
	}
	// Only posters of entries the plugin already knows, never any address.
	var u string
	a.view(func(s *State) {
		for _, e := range s.Entries {
			if e.MAL.ID == id {
				u = e.MAL.Picture
			}
		}
		for _, ps := range s.People {
			for _, e := range ps.Entries {
				if u == "" && e.MAL.ID == id {
					u = e.MAL.Picture
				}
			}
		}
	})
	a.previewMu.Lock()
	if u == "" && a.preview != nil {
		for _, e := range a.preview.Entries {
			if e.MAL.ID == id {
				u = e.MAL.Picture
			}
		}
	}
	a.previewMu.Unlock()
	if u == "" {
		return notFound()
	}
	b, err := a.mal.Picture(ctx, u)
	if err != nil {
		return notFound()
	}
	picMu.Lock()
	_ = ensureDir(dataPath(a.cfg.DataDir, "img"))
	_ = os.WriteFile(file, b, 0o600)
	picMu.Unlock()
	return pageAnswer{Status: 200, Body: b}
}

// ---- the page's data ----

type pageMAL struct {
	Configured bool   `json:"configured"`
	User       string `json:"user"`
	Pending    bool   `json:"pending"` // a sign-in was started
	Redirect   string `json:"redirect"`
}

type pageState struct {
	Version   string           `json:"version"`
	Connected bool             `json:"connected"`
	MAL       pageMAL          `json:"mal"`
	Prefs     Prefs            `json:"prefs"`
	Entries   []Entry          `json:"entries"`
	LastSync  time.Time        `json:"last_sync"`
	NextSync  time.Time        `json:"next_sync,omitempty"`
	EveryH    float64          `json:"every_hours"`
	History   []History        `json:"history"`
	People    []*PersonState   `json:"people"`
	Codes     []PendingCode    `json:"codes"`
	Progress  ProgressView     `json:"progress"`
	Preview   *Preview         `json:"preview,omitempty"`
	Removal   *removalResult   `json:"removal,omitempty"`
	Folders   []Folder         `json:"folders"`
	Rules     []Rules          `json:"rules"`
	Mapping   map[string]any   `json:"mapping"`
	Overrides map[int]Override `json:"overrides"`
	Statuses  []string         `json:"statuses"`
}

type removalResult struct {
	At    time.Time          `json:"at"`
	Items []RemovalCandidate `json:"items"`
	Error string             `json:"error,omitempty"`
}

func (a *App) pageState(ctx context.Context) pageState {
	ps := pageState{Version: version, Connected: a.ha != nil, Statuses: MALStatuses,
		MAL:    pageMAL{Configured: a.mal.Configured(), User: a.mal.SignedIn(), Redirect: a.cfg.MALRedirectURI},
		EveryH: a.cfg.SyncEvery.Hours(), Progress: a.progress.snapshot()}
	a.mal.mu.Lock()
	ps.MAL.Pending = a.mal.pending != nil
	a.mal.mu.Unlock()
	a.view(func(s *State) {
		ps.Prefs, ps.LastSync, ps.History = s.Prefs, s.LastSync, s.History
		ps.Entries = append([]Entry(nil), s.Entries...)
		ps.Overrides = make(map[int]Override, len(s.Overrides))
		for k, v := range s.Overrides {
			ps.Overrides[k] = v
		}
		for _, p := range s.People {
			cp := *p
			ps.People = append(ps.People, &cp)
		}
		for _, c := range s.Codes {
			if time.Now().Before(c.Expires) {
				ps.Codes = append(ps.Codes, c)
			}
		}
	})
	sort.Slice(ps.People, func(i, j int) bool { return strings.ToLower(ps.People[i].Name) < strings.ToLower(ps.People[j].Name) })
	if a.cfg.SyncEvery > 0 && !ps.LastSync.IsZero() {
		ps.NextSync = ps.LastSync.Add(a.cfg.SyncEvery)
	}
	a.previewMu.Lock()
	ps.Preview = a.preview
	ps.Removal = a.removal
	a.previewMu.Unlock()
	a.metaMu.Lock()
	ps.Folders, ps.Rules = a.folders, a.rules
	a.metaMu.Unlock()
	ps.Mapping = map[string]any{"count": a.maps.Count(), "fetched": a.maps.Fetched()}
	if ps.Entries == nil {
		ps.Entries = []Entry{}
	}
	return ps
}

// metaLoop keeps the Library folders and Pick rules for the Settings tab.
func (a *App) metaLoop(ctx context.Context) {
	for ctx.Err() == nil {
		if fs, err := a.ha.Folders(ctx); err == nil {
			a.metaMu.Lock()
			a.folders = fs
			a.metaMu.Unlock()
		}
		if rs, err := a.ha.PickRules(ctx); err == nil {
			a.metaMu.Lock()
			a.rules = rs
			a.metaMu.Unlock()
		}
		sleep(ctx, 10*time.Minute)
	}
}

// ---- commands ----

type cmdReply struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	Data  any    `json:"data,omitempty"`
}

// command runs one page command. Long work (syncs, batches) starts in the
// background and the page watches its progress; the rest answers at once,
// inside HolyArrs' ten-second limit for a page file.
func (a *App) command(ctx, appCtx context.Context, rest string) pageAnswer {
	parts := strings.SplitN(rest, "/", 4)
	if len(parts) < 3 || parts[0] != a.nonce {
		return pageAnswer{Status: 200, Body: []byte("window.__wmStale && window.__wmStale();")}
	}
	seq, err := strconv.Atoi(parts[1])
	if err != nil {
		return notFound()
	}
	var args json.RawMessage = []byte("{}")
	if len(parts) == 4 && parts[3] != "" && parts[3] != "_" {
		b, err := base64.RawURLEncoding.DecodeString(parts[3])
		if err != nil {
			return notFound()
		}
		args = b
	}
	data, err := a.run(ctx, appCtx, parts[2], args)
	r := cmdReply{OK: err == nil, Data: data}
	if err != nil {
		r.Error = err.Error()
	}
	b, _ := json.Marshal(r)
	return pageAnswer{Status: 200, Body: []byte(fmt.Sprintf("window.__wmReply(%d,%s);", seq, b))}
}

func (a *App) background(appCtx context.Context, name string, f func(ctx context.Context) error) error {
	if !a.work.TryLock() {
		return errBusy
	}
	a.work.Unlock()
	go func() {
		if err := f(appCtx); err != nil && !errors.Is(err, errBusy) {
			log.Printf("%s: %v", name, err)
		}
	}()
	return nil
}

func (a *App) run(ctx, appCtx context.Context, name string, raw json.RawMessage) (any, error) {
	switch name {
	case "ping":
		return "pong", nil

	case "sync", "preview":
		if a.mal.SignedIn() == "" && name == "preview" {
			return nil, errors.New("sign in to MyAnimeList first (Settings)")
		}
		return nil, a.background(appCtx, name, func(c context.Context) error { return a.RunAll(c, name == "preview") })

	case "dismiss_preview":
		a.previewMu.Lock()
		a.preview = nil
		a.previewMu.Unlock()
		return nil, nil

	case "search_all", "refresh_all":
		what := strings.TrimSuffix(name, "_all")
		return nil, a.background(appCtx, name, func(c context.Context) error { _, err := a.Batch(c, what); return err })

	case "removal":
		go func() {
			items, err := a.RemovalCandidates(appCtx)
			r := &removalResult{At: time.Now(), Items: items}
			if err != nil {
				r.Error = err.Error()
			}
			a.previewMu.Lock()
			a.removal = r
			a.previewMu.Unlock()
		}()
		return nil, nil

	case "remove":
		var in struct {
			IDs         []int64 `json:"ids"`
			DeleteFiles bool    `json:"delete_files"`
		}
		if err := json.Unmarshal(raw, &in); err != nil || len(in.IDs) == 0 {
			return nil, errors.New("pick what to remove")
		}
		return nil, a.background(appCtx, name, func(c context.Context) error {
			_, err := a.Remove(c, in.IDs, in.DeleteFiles)
			a.previewMu.Lock()
			a.removal = nil
			a.previewMu.Unlock()
			return err
		})

	case "prefs":
		var p Prefs
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, errors.New("those settings could not be read")
		}
		if err := checkPrefs(&p); err != nil {
			return nil, err
		}
		a.update(func(s *State) { s.Prefs = p })
		return p, nil

	case "lookup":
		var in struct {
			Kind string `json:"kind"`
			Term string `json:"term"`
		}
		if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.Term) == "" {
			return nil, errors.New("type a name to search for")
		}
		if a.ha == nil {
			return nil, errors.New("not connected to HolyArrs")
		}
		if in.Kind != "movie" {
			in.Kind = "show"
		}
		cands, err := newMatcher(a.maps, a.ha).Candidates(ctx, in.Kind, clip(in.Term, 200))
		if err != nil {
			return nil, err
		}
		type cand struct {
			Name     string `json:"name"`
			Year     int    `json:"year"`
			ID       string `json:"id"`
			Overview string `json:"overview"`
			Language string `json:"language"`
		}
		out := []cand{}
		for _, c := range cands {
			id := ""
			switch {
			case in.Kind == "show" && c.Ids.TVDB != "":
				id = "tvdb:" + c.Ids.TVDB
			case c.Ids.TMDB != "":
				id = "tmdb:" + c.Ids.TMDB
			case c.Ids.IMDb != "":
				id = "imdb:" + c.Ids.IMDb
			default:
				continue
			}
			out = append(out, cand{Name: c.Name, Year: c.Year, ID: id, Overview: clip(c.Overview, 240), Language: c.Language})
			if len(out) >= 10 {
				break
			}
		}
		return out, nil

	case "override":
		var in struct {
			MALID  int    `json:"mal_id"`
			Kind   string `json:"kind"`
			ID     string `json:"id"`
			Name   string `json:"name"`
			Season int    `json:"season"`
		}
		if err := json.Unmarshal(raw, &in); err != nil || in.MALID <= 0 || !validTitleID(in.ID) {
			return nil, errors.New("pick a match first")
		}
		if in.Kind != "movie" {
			in.Kind = "show"
		}
		if in.Season < 0 || in.Season > 200 {
			in.Season = 0
		}
		ov := Override{Kind: in.Kind, ID: in.ID, Name: clip(in.Name, 200), Season: in.Season}
		a.update(func(s *State) {
			s.Overrides[in.MALID] = ov
			for i := range s.Entries {
				if s.Entries[i].MAL.ID == in.MALID {
					mt := &Match{Kind: ov.Kind, ID: ov.ID, Name: ov.Name, Season: ov.Season, Source: "override"}
					fillIDs(mt)
					s.Entries[i].Match, s.Entries[i].Override = mt, true
					if s.Entries[i].TitleID == 0 {
						s.Entries[i].Status, s.Entries[i].Message = StPending, "Matched by hand; the next sync adds it"
					}
				}
			}
		})
		return nil, nil

	case "clear_override":
		var in struct {
			MALID int `json:"mal_id"`
		}
		_ = json.Unmarshal(raw, &in)
		a.update(func(s *State) {
			delete(s.Overrides, in.MALID)
			for i := range s.Entries {
				if s.Entries[i].MAL.ID == in.MALID {
					s.Entries[i].Override = false
					s.Entries[i].Message = "Back to automatic matching at the next sync"
				}
			}
		})
		return nil, nil

	case "mal_status":
		var in struct {
			MALID   int    `json:"mal_id"`
			Status  string `json:"status"`
			Score   int    `json:"score"`
			Watched int    `json:"watched"`
		}
		if err := json.Unmarshal(raw, &in); err != nil || in.MALID <= 0 {
			return nil, errors.New("pick an entry")
		}
		if err := a.mal.UpdateStatus(ctx, in.MALID, in.Status, in.Score, in.Watched); err != nil {
			return nil, err
		}
		a.update(func(s *State) {
			for i := range s.Entries {
				e := &s.Entries[i].MAL
				if e.ID == in.MALID {
					e.Status = in.Status
					if in.Score > 0 {
						e.Score = in.Score
					}
					if in.Watched > 0 {
						e.Watched = in.Watched
					}
				}
			}
		})
		return nil, nil

	case "keep", "search_one", "refresh_one":
		var in struct {
			TitleID int64 `json:"title_id"`
			Season  int   `json:"season"`
			On      bool  `json:"on"`
		}
		if err := json.Unmarshal(raw, &in); err != nil || in.TitleID <= 0 {
			return nil, errors.New("this entry is not in the Library")
		}
		if a.ha == nil {
			return nil, errors.New("not connected to HolyArrs")
		}
		var err error
		switch name {
		case "keep":
			if in.Season > 0 {
				err = a.ha.SetSeason(ctx, in.TitleID, in.Season, in.On)
			} else {
				err = a.ha.SetKeep(ctx, in.TitleID, in.On)
			}
			if err == nil {
				a.update(func(s *State) {
					for i := range s.Entries {
						if s.Entries[i].TitleID == in.TitleID {
							s.Entries[i].Keep = in.On
						}
					}
				})
			}
		case "search_one":
			err = a.ha.Search(ctx, in.TitleID, in.Season)
		case "refresh_one":
			err = a.ha.Refresh(ctx, in.TitleID)
		}
		a.forgetLibrary()
		return nil, err

	case "login_start":
		u, err := a.mal.StartLogin()
		return u, err

	case "login_finish":
		var in struct {
			Pasted string `json:"pasted"`
		}
		_ = json.Unmarshal(raw, &in)
		user, err := a.mal.FinishLogin(ctx, in.Pasted)
		if err == nil {
			a.publishWidget(appCtx)
		}
		return user, err

	case "logout":
		a.mal.Logout()
		return nil, nil

	case "link":
		var in struct {
			MALUser string `json:"mal_user"`
		}
		_ = json.Unmarshal(raw, &in)
		user := strings.TrimSpace(in.MALUser)
		if !validMALUser(user) {
			return nil, errors.New("type their MyAnimeList user name (letters, digits, - and _)")
		}
		if a.ha == nil {
			return nil, errors.New("not connected to HolyArrs")
		}
		if err := a.mal.CheckUser(ctx, user); err != nil {
			return nil, err
		}
		code, exp, err := a.ha.LinkCode(ctx, user)
		if err != nil {
			return nil, err
		}
		a.update(func(s *State) {
			keep := s.Codes[:0]
			for _, c := range s.Codes {
				if time.Now().Before(c.Expires) && !strings.EqualFold(c.MALUser, user) {
					keep = append(keep, c)
				}
			}
			s.Codes = append(keep, PendingCode{MALUser: user, Code: code, Expires: exp})
		})
		return map[string]any{"code": code, "expires": exp}, nil

	case "unlink":
		var in struct {
			UserID int64 `json:"user_id"`
		}
		_ = json.Unmarshal(raw, &in)
		if in.UserID <= 0 || a.ha == nil {
			return nil, errors.New("pick someone")
		}
		if err := a.ha.Unlink(ctx, in.UserID); err != nil {
			return nil, err
		}
		a.update(func(s *State) { delete(s.People, in.UserID) })
		return nil, nil

	case "forget_asked":
		var in struct {
			UserID int64 `json:"user_id"`
			MALID  int   `json:"mal_id"`
		}
		_ = json.Unmarshal(raw, &in)
		a.update(func(s *State) {
			if ps := s.People[in.UserID]; ps != nil {
				delete(ps.Asked, strconv.Itoa(in.MALID))
			}
		})
		return nil, nil

	case "clear_history":
		a.update(func(s *State) { s.History = nil })
		return nil, nil

	case "remap":
		go func() {
			if err := a.maps.Fetch(appCtx); err != nil {
				log.Printf("mapping: %v", err)
			}
		}()
		return nil, nil
	}
	return nil, fmt.Errorf("unknown command %q", clip(name, 30))
}

func validTitleID(id string) bool {
	k, v, ok := strings.Cut(id, ":")
	if !ok || v == "" || len(v) > 20 {
		return false
	}
	switch k {
	case "tvdb", "tmdb":
		_, err := strconv.Atoi(v)
		return err == nil
	case "imdb":
		return strings.HasPrefix(v, "tt")
	}
	return false
}

func validMALUser(u string) bool {
	if len(u) < 2 || len(u) > 32 {
		return false
	}
	for _, r := range u {
		if !(r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
			return false
		}
	}
	return true
}

func checkPrefs(p *Prefs) error {
	clean := func(in []string) []string {
		var out []string
		seen := map[string]bool{}
		for _, s := range in {
			for _, ok := range MALStatuses {
				if s == ok && !seen[s] {
					out = append(out, s)
					seen[s] = true
				}
			}
		}
		return out
	}
	p.Statuses = clean(p.Statuses)
	p.FamilyStatuses = clean(p.FamilyStatuses)
	if len(p.Statuses) == 0 {
		return errors.New("pick at least one of your MAL lists to sync")
	}
	if len(p.FamilyStatuses) == 0 {
		p.FamilyStatuses = []string{"watching", "plan_to_watch"}
	}
	if p.ScoreHigh < 1 || p.ScoreHigh > 10 {
		p.ScoreHigh = 8
	}
	if p.ScoreMed < 1 || p.ScoreMed > p.ScoreHigh {
		p.ScoreMed = min(6, p.ScoreHigh)
	}
	for _, v := range []*int64{&p.ShowFolder, &p.MovieFolder, &p.ShowRules, &p.MovieRules} {
		if *v < 0 {
			*v = 0
		}
	}
	return nil
}
