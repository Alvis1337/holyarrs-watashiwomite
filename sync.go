package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// skipReason says why a MAL entry is filtered out by type, or "".
func skipReason(e MALEntry, p Prefs) string {
	t := e.MediaType
	switch {
	case t == "music" || t == "pv" || t == "cm":
		return "Music videos and promos are never added"
	case p.OnlyMain && t != "tv" && t != "ona" && t != "unknown" && t != "":
		return "Only main series: " + t
	case p.SkipOVAs && t == "ova":
		return "OVAs are skipped"
	case p.SkipSpecials && (t == "special" || t == "tv_special"):
		return "Specials are skipped"
	case p.SkipMovies && t == "movie":
		return "Movies are skipped"
	}
	return ""
}

// monitorFor turns a MAL score into how much to keep up to date, as the app's
// score-based monitoring: all, future (episodes still to air) or none.
func monitorFor(score int, p Prefs) string {
	if !p.ScoreMonitor || score <= 0 {
		return "all"
	}
	switch {
	case score >= p.ScoreHigh:
		return "all"
	case score >= p.ScoreMed:
		return "future"
	}
	return "none"
}

// seasonOf picks the season figures of one entry from a show's seasons:
// its own season when known, else the whole show.
func seasonOf(ss []Season, n int) (keep bool, have, total, getting int) {
	any := false
	for _, s := range ss {
		if n > 0 && s.Number != n {
			continue
		}
		if n == 0 && s.Number == 0 {
			continue // specials don't count for a whole show
		}
		any = true
		keep = keep || s.KeepUpToDate
		have += s.InLibrary
		total += s.Aired
		getting += s.Downloading
	}
	if !any {
		return false, 0, 0, 0
	}
	return
}

// syncOwner is the app's runSync / computeSyncPreview: the owner's list,
// straight into the Library.
func (a *App) syncOwner(ctx context.Context, preview bool) (History, error) {
	start := time.Now()
	var p Prefs
	var ovs map[int]Override
	var byPlugin map[int64]int
	a.view(func(s *State) {
		p = s.Prefs
		ovs = make(map[int]Override, len(s.Overrides))
		for k, v := range s.Overrides {
			ovs[k] = v
		}
		byPlugin = make(map[int64]int, len(s.ByPlugin))
		for k, v := range s.ByPlugin {
			byPlugin[k] = v
		}
	})
	h := History{At: start, Who: "you"}
	if a.ha == nil {
		return h, errors.New("HolyArrs did not give the plugin an address")
	}
	a.progress.set("Reading your MAL list…", 0, 0)
	// The whole list, so removal can tell "left the synced lists" from
	// "marked Completed" from "gone from MAL".
	all, err := a.mal.List(ctx, "", nil)
	if err != nil {
		return h, err
	}
	statusOf := make(map[int]string, len(all))
	want := map[string]bool{}
	for _, s := range p.Statuses {
		want[s] = true
	}
	var list []MALEntry
	for _, e := range all {
		statusOf[e.ID] = e.Status
		if want[e.Status] {
			list = append(list, e)
		}
	}
	a.progress.set("Reading the Library…", 0, len(list))
	lib, err := a.library(ctx, 0)
	if err != nil {
		return h, err
	}
	mt := newMatcher(a.maps, a.ha)
	seasons := map[int64][]Season{}
	readSeasons := func(id int64) []Season {
		if v, ok := seasons[id]; ok {
			return v
		}
		v, err := a.ha.Seasons(ctx, id)
		if err != nil {
			log.Printf("seasons of %d: %v", id, err)
		}
		seasons[id] = v
		return v
	}
	entries := make([]Entry, 0, len(list))
	for i, e := range list {
		if ctx.Err() != nil {
			return h, ctx.Err()
		}
		a.progress.set(fmt.Sprintf("%d/%d: %s", i+1, len(list), e.Title), i, len(list))
		a.queueScore(e.ID, e.Mean)
		en := Entry{MAL: e}
		if r := skipReason(e, p); r != "" {
			en.Status, en.Message = StSkipped, r
			h.Skipped++
			entries = append(entries, en)
			continue
		}
		var ov *Override
		if o, ok := ovs[e.ID]; ok {
			ov, en.Override = &o, true
		}
		m, err := mt.Match(ctx, e, ov)
		if err != nil {
			en.Status, en.Message = StError, "Lookup failed: "+err.Error()
			h.Errors++
			entries = append(entries, en)
			continue
		}
		if m == nil {
			en.Status, en.Message = StNotFound, "No match; use Fix match"
			h.NotFound++
			entries = append(entries, en)
			continue
		}
		en.Match = m
		mon := monitorFor(e.Score, p)
		en.Monitor = mon
		if t := lib.Find(m, e); t != nil {
			en.Status, en.TitleID, en.TitleName = StSynced, t.ID, t.Name
			_, en.ByPlugin = byPlugin[t.ID]
			if t.Kind == "show" {
				ss := readSeasons(t.ID)
				en.Keep, en.Have, en.Total, en.Getting = seasonOf(ss, m.Season)
				// The list holds this season, the Library has the show but not
				// this season kept up to date: turn it on, as the app's add would.
				if p.ListSeasons && m.Season > 0 && !en.Keep && mon == "all" && len(ss) > 0 && hasSeason(ss, m.Season) {
					if preview {
						en.Status, en.Message = StPending, fmt.Sprintf("Season %d would be kept up to date", m.Season)
						h.Added++
					} else if err := a.ha.SetSeason(ctx, t.ID, m.Season, true); err != nil {
						en.Message = "Turning the season on failed: " + err.Error()
					} else {
						en.Keep = true
						h.Seasons++
						delete(seasons, t.ID)
						if p.SearchOnAdd {
							_ = a.ha.Search(ctx, t.ID, m.Season)
						}
					}
				}
			} else {
				en.Keep = t.KeepUpToDate
			}
			if en.Status == StSynced {
				h.Synced++
			}
			entries = append(entries, en)
			continue
		}
		if preview {
			en.Status, en.Message = StPending, "Would be added"
			h.Added++
			entries = append(entries, en)
			continue
		}
		id, err := a.add(ctx, m, mon, p)
		switch {
		case err != nil && isStatus(err, http.StatusConflict):
			// Already there under ids we didn't know: read the Library again.
			a.forgetLibrary()
			if lib2, err2 := a.library(ctx, 0); err2 == nil {
				lib = lib2
			}
			if t := lib.Find(m, e); t != nil {
				en.Status, en.TitleID, en.TitleName = StSynced, t.ID, t.Name
				h.Synced++
			} else {
				en.Status, en.Message = StError, err.Error()
				h.Errors++
			}
		case err != nil:
			en.Status, en.Message = StError, "Adding failed: "+err.Error()
			h.Errors++
		default:
			en.Status, en.TitleID, en.TitleName, en.ByPlugin, en.Keep = StAdded, id, m.Name, true, mon != "none"
			h.Added++
			h.Synced++
			byPlugin[id] = e.ID
			lib.titles = append(lib.titles, Title{ID: id, Kind: m.Kind, Name: m.Name,
				Ids: Ids{TVDB: itoa(m.TVDB), TMDB: itoa(m.TMDB), IMDb: m.IMDb}})
			*lib = *newLibrary(lib.titles)
			a.update(func(s *State) { s.ByPlugin[id] = e.ID })
		}
		entries = append(entries, en)
	}
	// Titles this plugin added whose anime left the synced lists.
	var removing []RemovalCandidate
	if p.AutoRemove && len(all) > 0 {
		removing = a.leftLists(entries, statusOf, byPlugin, lib, p)
	}
	if !preview {
		for i, c := range removing {
			a.progress.set(fmt.Sprintf("Removing %d/%d: %s", i+1, len(removing), c.Name), i, len(removing))
			if err := a.removeTitle(ctx, c.TitleID, p.RemoveFiles); err != nil {
				log.Printf("remove %s: %v", c.Name, err)
				continue
			}
			h.Removed++
		}
	}
	h.Total = len(entries)
	h.Took = time.Since(start).Round(time.Second).String()
	sortEntries(entries)
	if preview {
		a.previewMu.Lock()
		a.preview = &Preview{At: time.Now(), Entries: entries, Summary: h, Removing: removing}
		a.previewMu.Unlock()
		return h, nil
	}
	a.update(func(s *State) {
		s.Entries, s.LastSync = entries, time.Now()
		s.addHistory(h)
	})
	a.forgetLibrary()
	if h.Added > 0 || h.Seasons > 0 || h.Removed > 0 {
		a.notifyAdded(ctx, entries, h, removing)
	}
	return h, nil
}

// leftLists is the titles Watashiwomite added that no synced list holds any
// more: not this sync's entries, not a linked person's. With KeepCompleted, an
// anime marked Completed on MAL stays. Titles already gone from HolyArrs are
// forgotten.
func (a *App) leftLists(entries []Entry, statusOf map[int]string, byPlugin map[int64]int, lib *Library, p Prefs) []RemovalCandidate {
	onList := map[int64]bool{}
	for _, e := range entries {
		if e.TitleID > 0 && e.Status != StSkipped {
			onList[e.TitleID] = true
		}
	}
	a.view(func(s *State) {
		for _, ps := range s.People {
			for _, e := range ps.Entries {
				if e.TitleID > 0 {
					onList[e.TitleID] = true
				}
			}
		}
	})
	var out, gone []RemovalCandidate
	for tid, mal := range byPlugin {
		t := lib.byID[tid]
		if t == nil {
			gone = append(gone, RemovalCandidate{TitleID: tid})
			continue
		}
		if onList[tid] {
			continue
		}
		st := statusOf[mal]
		if p.KeepCompleted && st == "completed" {
			continue
		}
		why := "Not on MyAnimeList any more"
		if st != "" {
			why = "Now " + statusLabel[st] + " on MAL, not a synced list"
		}
		out = append(out, RemovalCandidate{TitleID: tid, Name: t.Name, Kind: t.Kind, MALID: mal, Why: why})
	}
	if len(gone) > 0 && len(lib.titles) > 0 {
		a.update(func(s *State) {
			for _, g := range gone {
				delete(s.ByPlugin, g.TitleID)
			}
		})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// removeTitle takes one title the plugin added out of HolyArrs: first its
// downloads (cancelled, partial data deleted; HolyArrs keeps them otherwise),
// then the title itself.
func (a *App) removeTitle(ctx context.Context, titleID int64, deleteFiles bool) error {
	if ds, err := a.ha.DownloadsOf(ctx, titleID); err == nil {
		for _, d := range ds {
			if err := a.ha.RemoveDownload(ctx, d); err != nil {
				log.Printf("download %d of title %d: %v", d, titleID, err)
			}
		}
	} else {
		log.Printf("downloads of title %d: %v", titleID, err)
	}
	if err := a.ha.Delete(ctx, titleID, deleteFiles); err != nil {
		return err
	}
	a.update(func(s *State) { delete(s.ByPlugin, titleID) })
	return nil
}

func hasSeason(ss []Season, n int) bool {
	for _, s := range ss {
		if s.Number == n {
			return true
		}
	}
	return false
}

// add puts one matched title into the Library and starts its search.
func (a *App) add(ctx context.Context, m *Match, mon string, p Prefs) (int64, error) {
	if m.Kind == "movie" {
		body := map[string]any{"id": m.ID, "keep_up_to_date": mon != "none", "search_on_add": p.SearchOnAdd && mon == "all"}
		if p.MovieFolder > 0 {
			body["library_folder_id"] = p.MovieFolder
		}
		if p.MovieRules > 0 {
			body["pick_rules_id"] = p.MovieRules
		}
		return a.ha.AddMovie(ctx, body)
	}
	seasonOnly := p.ListSeasons && m.Season > 0 && mon == "all"
	body := map[string]any{"id": m.ID, "keep_up_to_date": mon != "none", "search_on_add": false}
	switch {
	case seasonOnly:
		body["seasons"], body["new_seasons"] = "none", "none"
	case mon == "future":
		body["seasons"], body["new_seasons"] = "future", "all"
	case mon == "none":
		body["seasons"], body["new_seasons"] = "none", "none"
	default:
		body["seasons"], body["new_seasons"] = "all", "all"
	}
	if p.ShowFolder > 0 {
		body["library_folder_id"] = p.ShowFolder
	}
	if p.ShowRules > 0 {
		body["pick_rules_id"] = p.ShowRules
	}
	id, err := a.ha.AddShow(ctx, body)
	if err != nil || id == 0 {
		if err == nil {
			err = errors.New("HolyArrs did not say the new title's id")
		}
		return id, err
	}
	if seasonOnly {
		if err := a.ha.SetSeason(ctx, id, m.Season, true); err != nil {
			log.Printf("season %d of %d: %v", m.Season, id, err)
		}
	}
	if p.SearchOnAdd && mon == "all" {
		season := 0
		if seasonOnly {
			season = m.Season
		}
		if err := a.ha.Search(ctx, id, season); err != nil {
			log.Printf("search %d: %v", id, err)
		}
	}
	return id, nil
}

func sortEntries(es []Entry) {
	rank := map[string]int{StError: 0, StNotFound: 1, StPending: 2, StAdded: 3, StLimit: 4, StAsked: 5, StSynced: 6, StSkipped: 7}
	sort.SliceStable(es, func(i, j int) bool {
		if rank[es[i].Status] != rank[es[j].Status] {
			return rank[es[i].Status] < rank[es[j].Status]
		}
		return strings.ToLower(es[i].MAL.Title) < strings.ToLower(es[j].MAL.Title)
	})
}

func itoa(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// syncFamily turns each linked person's MAL list into requests made as them,
// so their own weekly limits and approval apply. Returns how many it asked.
func (a *App) syncFamily(ctx context.Context) (int, error) {
	links, err := a.ha.Links(ctx)
	if err != nil && (isStatus(err, http.StatusForbidden) || isStatus(err, http.StatusNotFound)) {
		// HolyArrs before the links route (1.3.1): use who the owner named.
		links = nil
		a.view(func(s *State) {
			for _, as := range s.Assigned {
				links = append(links, Link{UserID: as.UserID, External: as.MALUser})
			}
		})
		sort.Slice(links, func(i, j int) bool { return links[i].UserID < links[j].UserID })
	} else if err != nil {
		return 0, err
	}
	names := map[int64]string{}
	if us, err := a.ha.Users(ctx); err == nil {
		for _, u := range us {
			names[u.ID] = u.Name
		}
	}
	var p Prefs
	var ovs map[int]Override
	a.view(func(s *State) {
		p = s.Prefs
		ovs = make(map[int]Override, len(s.Overrides))
		for k, v := range s.Overrides {
			ovs[k] = v
		}
		// People who unlinked in HolyArrs are dropped.
		keep := map[int64]bool{}
		for _, l := range links {
			keep[l.UserID] = true
		}
		for id := range s.Assigned {
			keep[id] = true
		}
		for id := range s.People {
			if !keep[id] {
				delete(s.People, id)
			}
		}
	})
	lib, err := a.library(ctx, 0)
	if err != nil {
		return 0, err
	}
	mt := newMatcher(a.maps, a.ha)
	total := 0
	for li, l := range links {
		start := time.Now()
		user := strings.TrimPrefix(l.External, "mal:")
		name := names[l.UserID]
		if name == "" {
			name = "person " + strconv.FormatInt(l.UserID, 10)
		}
		a.progress.set(fmt.Sprintf("Family %d/%d: %s", li+1, len(links), name), li, len(links))
		var asked map[string]int64
		a.view(func(s *State) {
			if ps := s.People[l.UserID]; ps != nil && ps.Asked != nil {
				asked = make(map[string]int64, len(ps.Asked))
				for k, v := range ps.Asked {
					asked[k] = v
				}
			}
		})
		if asked == nil {
			asked = map[string]int64{}
		}
		ps := &PersonState{UserID: l.UserID, Name: name, MALUser: user, LastSync: time.Now(), Asked: asked}
		h := History{At: start, Who: name}
		list, err := a.mal.List(ctx, user, p.FamilyStatuses)
		if err != nil {
			ps.Error = err.Error()
			h.Error = clip(err.Error(), 200)
		}
		limited := false
		for _, e := range list {
			if ctx.Err() != nil {
				return total, ctx.Err()
			}
			a.queueScore(e.ID, e.Mean)
			en := Entry{MAL: e}
			if r := skipReason(e, p); r != "" {
				en.Status, en.Message = StSkipped, r
				h.Skipped++
				ps.Entries = append(ps.Entries, en)
				continue
			}
			var ov *Override
			if o, ok := ovs[e.ID]; ok {
				ov = &o
			}
			m, err := mt.Match(ctx, e, ov)
			if err != nil || m == nil {
				en.Status, en.Message = StNotFound, "No match"
				if err != nil {
					en.Status, en.Message = StError, err.Error()
					h.Errors++
				} else {
					h.NotFound++
				}
				ps.Entries = append(ps.Entries, en)
				continue
			}
			en.Match = m
			key := strconv.Itoa(e.ID)
			if t := lib.Find(m, e); t != nil {
				en.TitleID, en.TitleName = t.ID, t.Name
				keep := t.KeepUpToDate
				if t.Kind == "show" && m.Season > 0 {
					if ss, err := a.ha.Seasons(ctx, t.ID); err == nil && hasSeason(ss, m.Season) {
						keep, en.Have, en.Total, en.Getting = seasonOf(ss, m.Season)
					}
				}
				if keep || t.Kind == "movie" {
					en.Status, en.Keep = StSynced, keep
					h.Synced++
					ps.Entries = append(ps.Entries, en)
					continue
				}
			}
			if _, done := asked[key]; done {
				en.Status, en.Message = StAsked, "Requested "+time.Unix(asked[key], 0).Format("2 Jan")
				ps.Entries = append(ps.Entries, en)
				continue
			}
			if limited {
				en.Status, en.Message = StLimit, "Weekly request limit reached; tried again next sync"
				ps.Entries = append(ps.Entries, en)
				continue
			}
			body := map[string]any{"id": m.ID, "kind": m.Kind}
			if m.Kind == "show" && p.ListSeasons && m.Season > 0 {
				body["seasons"] = []int{m.Season}
			}
			err = a.ha.Ask(ctx, l.UserID, body)
			switch {
			case err == nil:
				asked[key] = time.Now().Unix()
				en.Status, en.Message = StAsked, "Requested now"
				h.Asked++
				total++
			case isStatus(err, http.StatusTooManyRequests) || (err != nil && strings.Contains(strings.ToLower(err.Error()), "limit")):
				limited = true
				en.Status, en.Message = StLimit, "Weekly request limit reached; tried again next sync"
			case isStatus(err, http.StatusForbidden) && strings.Contains(err.Error(), "linked"):
				// They haven't entered their code yet: stop for now, nothing is marked.
				ps.Error = name + " hasn't entered their code yet (My account → Linked plugins in HolyArrs)."
				limited = true
				en.Status, en.Message = StPending, "Waiting for their code"
			case isStatus(err, http.StatusForbidden):
				en.Status, en.Message = StError, "Not allowed to make requests: "+err.Error()
				h.Errors++
			case isStatus(err, http.StatusConflict):
				asked[key] = time.Now().Unix()
				en.Status, en.Message = StAsked, "Already requested or in the Library"
			default:
				en.Status, en.Message = StError, "Request failed: "+err.Error()
				h.Errors++
			}
			ps.Entries = append(ps.Entries, en)
		}
		sortEntries(ps.Entries)
		h.Total = len(ps.Entries)
		h.Took = time.Since(start).Round(time.Second).String()
		a.update(func(s *State) {
			s.People[l.UserID] = ps
			if err == nil || len(list) > 0 {
				s.addHistory(h)
			}
		})
	}
	return total, nil
}

// RemovalCandidate is a title Watashiwomite added whose MAL entry left every
// synced list (the app's removal diff).
type RemovalCandidate struct {
	TitleID int64  `json:"title_id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	MALID   int    `json:"mal_id"`
	MALName string `json:"mal_name,omitempty"`
	Why     string `json:"why"`
}

func (a *App) RemovalCandidates(ctx context.Context) ([]RemovalCandidate, error) {
	lib, err := a.library(ctx, time.Minute)
	if err != nil {
		return nil, err
	}
	var out []RemovalCandidate
	a.view(func(s *State) {
		onList := map[int64]bool{}
		for _, e := range s.Entries {
			if e.TitleID > 0 && e.Status != StSkipped {
				onList[e.TitleID] = true
			}
		}
		for _, ps := range s.People {
			for _, e := range ps.Entries {
				if e.TitleID > 0 {
					onList[e.TitleID] = true
				}
			}
		}
		malName := map[int]string{}
		for _, e := range s.Entries {
			malName[e.MAL.ID] = e.MAL.Title
		}
		for tid, mal := range s.ByPlugin {
			if onList[tid] {
				continue
			}
			t := lib.byID[tid]
			if t == nil {
				continue // already gone from the Library
			}
			out = append(out, RemovalCandidate{TitleID: tid, Name: t.Name, Kind: t.Kind, MALID: mal, MALName: malName[mal],
				Why: "Added by Watashiwomite, no longer on a synced MAL list"})
		}
	})
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	// Drop titles HolyArrs no longer has.
	a.update(func(s *State) {
		for tid := range s.ByPlugin {
			if lib.byID[tid] == nil && len(lib.titles) > 0 {
				delete(s.ByPlugin, tid)
			}
		}
	})
	return out, nil
}

// Remove deletes chosen candidates. Only titles Watashiwomite added can go.
func (a *App) Remove(ctx context.Context, ids []int64, deleteFiles bool) (int, error) {
	done, err := a.begin("remove")
	if err != nil {
		return 0, err
	}
	n := 0
	defer func() { done(plural(n, "title", "titles") + " removed") }()
	for i, id := range ids {
		var ours bool
		a.view(func(s *State) { _, ours = s.ByPlugin[id] })
		if !ours {
			continue
		}
		a.progress.set(fmt.Sprintf("Removing %d/%d", i+1, len(ids)), i, len(ids))
		if err := a.removeTitle(ctx, id, deleteFiles); err != nil {
			log.Printf("remove %d: %v", id, err)
			continue
		}
		n++
		a.update(func(s *State) {
			for i := range s.Entries {
				if s.Entries[i].TitleID == id {
					s.Entries[i].TitleID, s.Entries[i].Status, s.Entries[i].Message = 0, StPending, "Removed from the Library"
				}
			}
		})
	}
	a.forgetLibrary()
	return n, nil
}

// Batch runs the app's Sonarr Actions over every synced entry: "search"
// (search missing) or "refresh" (refresh metadata).
func (a *App) Batch(ctx context.Context, what string) (int, error) {
	done, err := a.begin(what)
	if err != nil {
		return 0, err
	}
	n := 0
	defer func() {
		verb := "searches started"
		if what == "refresh" {
			verb = "refreshes started"
		}
		done(fmt.Sprintf("%d %s", n, verb))
	}()
	type job struct {
		id     int64
		season int
	}
	var jobs []job
	seen := map[string]bool{}
	a.view(func(s *State) {
		for _, e := range s.Entries {
			if e.TitleID == 0 || (e.Status != StSynced && e.Status != StAdded) {
				continue
			}
			season := 0
			if what == "search" && e.Match != nil && s.Prefs.ListSeasons {
				season = e.Match.Season
			}
			if what == "search" && e.Total > 0 && e.Have >= e.Total {
				continue // nothing missing
			}
			k := fmt.Sprintf("%d/%d", e.TitleID, season)
			if what == "refresh" {
				k = fmt.Sprint(e.TitleID)
			}
			if !seen[k] {
				seen[k] = true
				jobs = append(jobs, job{e.TitleID, season})
			}
		}
	})
	for i, j := range jobs {
		if ctx.Err() != nil {
			break
		}
		a.progress.set(fmt.Sprintf("%d/%d", i+1, len(jobs)), i, len(jobs))
		var err error
		if what == "refresh" {
			err = a.ha.Refresh(ctx, j.id)
		} else {
			err = a.ha.Search(ctx, j.id, j.season)
		}
		if err != nil {
			log.Printf("%s %d: %v", what, j.id, err)
			continue
		}
		n++
		sleep(ctx, 300*time.Millisecond) // searches are heavy routes
	}
	return n, nil
}

func (a *App) notifyAdded(ctx context.Context, es []Entry, h History, removed []RemovalCandidate) {
	var on bool
	a.view(func(s *State) { on = s.Prefs.Notify })
	if !on || a.ha == nil {
		return
	}
	var names []string
	for _, e := range es {
		if e.Status == StAdded {
			names = append(names, e.MAL.Title)
		}
	}
	var parts []string
	if h.Added > 0 {
		parts = append(parts, "added "+plural(h.Added, "anime", "anime"))
	}
	if h.Seasons > 0 {
		parts = append(parts, "turned on "+plural(h.Seasons, "season", "seasons"))
	}
	if h.Removed > 0 {
		parts = append(parts, "removed "+plural(h.Removed, "title", "titles"))
	}
	subject := "Watashiwomite " + strings.Join(parts, ", ")
	text := strings.Join(names, ", ")
	if h.Removed > 0 {
		var rn []string
		for _, r := range removed {
			rn = append(rn, r.Name)
		}
		if text != "" {
			text += ". "
		}
		text += "Removed (left your lists): " + strings.Join(rn, ", ")
	}
	if text == "" {
		text = "From your MyAnimeList list."
	}
	if err := a.ha.Notify(ctx, subject, text); err != nil {
		log.Printf("alert: %v", err)
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func joinParts(p []string) string {
	if len(p) == 0 {
		return "Nothing to do."
	}
	s := strings.Join(p, "; ")
	return strings.ToUpper(s[:1]) + s[1:] + "."
}
