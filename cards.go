package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
)

// Card is a Home widget or title page section: plain data HolyArrs draws.
type Card struct {
	Title string    `json:"title"`
	Rows  []CardRow `json:"rows"`
}

type CardRow struct {
	Text    string `json:"text"`
	Sub     string `json:"sub,omitempty"`
	TitleID int64  `json:"title_id,omitempty"`
	Link    string `json:"link,omitempty"`
}

const pageLink = "/plugins/watashiwomite/dashboard"

// cardText keeps text inside HolyArrs' card rules: plain, at most 200.
func cardText(s string) string {
	s = strings.NewReplacer("<", "‹", ">", "›").Replace(strings.TrimSpace(s))
	return clip(s, 200)
}

var statusLabel = map[string]string{
	"watching": "Watching", "plan_to_watch": "Plan to watch", "completed": "Completed",
	"on_hold": "On hold", "dropped": "Dropped",
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return plural(int(d.Minutes()), "minute", "minutes") + " ago"
	case d < 48*time.Hour:
		return plural(int(d.Hours()), "hour", "hours") + " ago"
	}
	return plural(int(d.Hours()/24), "day", "days") + " ago"
}

// widgetCard is the Home card: the app's four hero stats, then family.
func (a *App) widgetCard() Card {
	c := Card{Title: "MyAnimeList"}
	a.view(func(s *State) {
		var synced, need, errs, getting int
		for _, e := range s.Entries {
			switch e.Status {
			case StSynced, StAdded:
				synced++
				if e.Getting > 0 {
					getting++
				}
			case StNotFound, StPending:
				need++
			case StError:
				errs++
			}
		}
		total := len(s.Entries)
		if total == 0 && a.mal.SignedIn() == "" {
			c.Rows = append(c.Rows, CardRow{Text: "Not signed in to MyAnimeList", Sub: "Open the Watashiwomite page to sign in", Link: pageLink})
			return
		}
		c.Rows = append(c.Rows, CardRow{
			Text: fmt.Sprintf("%d of %d in the Library", synced, total),
			Sub:  fmt.Sprintf("%d need a match · %d errors · last sync %s", need, errs, ago(s.LastSync)),
			Link: pageLink,
		})
		if getting > 0 {
			c.Rows = append(c.Rows, CardRow{Text: plural(getting, "anime downloading", "anime downloading"), Link: pageLink})
		}
		if len(s.History) > 0 && s.History[0].Who == "you" && s.History[0].Added > 0 {
			c.Rows = append(c.Rows, CardRow{Text: plural(s.History[0].Added, "added by the last sync", "added by the last sync"), Link: pageLink})
		}
		if n := len(s.People); n > 0 {
			asked := 0
			for _, ps := range s.People {
				for _, e := range ps.Entries {
					if e.Status == StAsked {
						asked++
					}
				}
			}
			c.Rows = append(c.Rows, CardRow{Text: plural(n, "linked family list", "linked family lists"), Sub: plural(asked, "request", "requests") + " made", Link: pageLink})
		}
	})
	for i := range c.Rows {
		c.Rows[i].Text, c.Rows[i].Sub = cardText(c.Rows[i].Text), cardText(c.Rows[i].Sub)
	}
	return c
}

func (a *App) publishWidget(ctx context.Context) {
	if a.ha == nil {
		return
	}
	if err := a.ha.SetWidget(ctx, a.widgetCard()); err != nil {
		log.Printf("home widget: %v", err)
	}
}

// widgetLoop keeps the Home card fresh ("last sync 3 hours ago").
func (a *App) widgetLoop(ctx context.Context) {
	for ctx.Err() == nil {
		a.publishWidget(ctx)
		sleep(ctx, 15*time.Minute)
	}
}

// section answers a title page: which MAL entries this title is, the MAL
// score, and where it sits on your list and your family's.
func (a *App) section(ctx context.Context, j Job) (any, error) {
	var in struct {
		TitleID int64 `json:"title_id"`
	}
	if err := json.Unmarshal(j.Payload, &in); err != nil || in.TitleID <= 0 {
		return nil, nil
	}
	lib, err := a.library(ctx, 10*time.Minute)
	if err != nil {
		return nil, nil
	}
	t := lib.byID[in.TitleID]
	if t == nil || (t.Kind != "show" && t.Kind != "movie") {
		return nil, nil
	}
	tmdb, _ := strconv.Atoi(t.Ids.TMDB)
	tvdb, _ := strconv.Atoi(t.Ids.TVDB)
	ids := a.maps.ByIDs(t.Kind, tmdb, tvdb)
	mine := map[int]Entry{}
	type famEntry struct {
		who string
		e   Entry
	}
	fam := map[int][]famEntry{}
	a.view(func(s *State) {
		for _, e := range s.Entries {
			if e.TitleID == t.ID || containsInt(ids, e.MAL.ID) {
				mine[e.MAL.ID] = e
			}
		}
		for _, ps := range s.People {
			for _, e := range ps.Entries {
				if e.TitleID == t.ID || containsInt(ids, e.MAL.ID) {
					fam[e.MAL.ID] = append(fam[e.MAL.ID], famEntry{ps.Name, e})
				}
			}
		}
	})
	// Entries on a list but not in the mapping (a lookup or Fix match).
	for id := range mine {
		if !containsInt(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	c := Card{Title: "MyAnimeList"}
	for _, id := range ids {
		if len(c.Rows) >= 18 {
			break
		}
		mp, _ := a.maps.Get(id)
		e, onMine := mine[id]
		name := e.MAL.Title
		if name == "" {
			if sc, ok := a.score(id); ok && sc.Title != "" {
				name = sc.Title
			} else {
				name = fmt.Sprintf("MAL #%d", id)
			}
		}
		var sub []string
		if s := mp.Season(); s > 0 && t.Kind == "show" {
			name = fmt.Sprintf("Season %d · %s", s, name)
		}
		if sc, ok := a.score(id); ok && sc.Mean > 0 {
			sub = append(sub, fmt.Sprintf("%.2f on MAL", sc.Mean))
		} else if e.MAL.Mean > 0 {
			sub = append(sub, fmt.Sprintf("%.2f on MAL", e.MAL.Mean))
		}
		if onMine {
			you := "You: " + statusLabel[e.MAL.Status]
			if e.MAL.Episodes > 0 {
				you += fmt.Sprintf(" %d/%d", e.MAL.Watched, e.MAL.Episodes)
			}
			if e.MAL.Score > 0 {
				you += fmt.Sprintf(" · scored %d", e.MAL.Score)
			}
			sub = append(sub, you)
		}
		for _, f := range fam[id] {
			sub = append(sub, f.who+": "+statusLabel[f.e.MAL.Status])
		}
		if !onMine && len(fam[id]) == 0 {
			sub = append(sub, "Not on a synced list")
		}
		c.Rows = append(c.Rows, CardRow{Text: cardText(name), Sub: cardText(strings.Join(sub, " · ")), Link: pageLink})
		a.queueScore(id, 0)
	}
	return c, nil
}

func containsInt(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// ratings answers HolyArrs' metadata hook with the MAL community score. It
// must answer within two seconds, so it only reads the kept scores and
// queues a fetch for next time.
func (a *App) ratings(ctx context.Context, j Job) (any, error) {
	if j.Op != "ratings" {
		return map[string]any{}, nil
	}
	var in struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	_ = json.Unmarshal(j.Payload, &in)
	tmdb, _ := strconv.Atoi(strings.TrimPrefix(in.ID, "tmdb:"))
	scores := []map[string]any{}
	if tmdb > 0 {
		var ids []int
		if in.Kind == "movie" {
			ids = a.maps.ByIDs("movie", tmdb, 0)
		} else {
			ids = a.maps.ByIDs("show", tmdb, 0)
		}
		if len(ids) > 0 {
			if sc, ok := a.score(ids[0]); ok && sc.Mean > 0 {
				scores = append(scores, map[string]any{"source": "MyAnimeList", "value": sc.Mean, "max": 10, "votes": sc.Users})
			} else {
				a.queueScore(ids[0], 0)
			}
		}
	}
	return map[string]any{"scores": scores}, nil
}

func (a *App) score(id int) (ScoreCache, bool) {
	var sc ScoreCache
	var ok bool
	a.view(func(s *State) { sc, ok = s.Scores[id] })
	return sc, ok
}

// queueScore notes a MAL id whose score to fetch; known (a list's mean
// carries no vote count) or fresh ones are kept as they are.
func (a *App) queueScore(id int, mean float64) {
	if id <= 0 {
		return
	}
	sc, ok := a.score(id)
	if ok && time.Since(time.Unix(sc.At, 0)) < 7*24*time.Hour {
		return
	}
	if mean > 0 && !ok {
		a.update(func(s *State) { s.Scores[id] = ScoreCache{Mean: mean} })
	}
	select {
	case a.scoreQ <- id:
	default:
	}
}

// scoreLoop fetches queued MAL scores, gently (MAL's API is shared).
func (a *App) scoreLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-a.scoreQ:
			if sc, ok := a.score(id); ok && time.Since(time.Unix(sc.At, 0)) < 7*24*time.Hour {
				continue
			}
			if !a.mal.Configured() {
				continue
			}
			n, users, err := a.mal.Anime(ctx, id)
			if err != nil {
				sleep(ctx, 5*time.Second)
				continue
			}
			a.update(func(s *State) {
				s.Scores[id] = ScoreCache{Mean: n.Mean, Users: users, Title: n.Title, At: time.Now().Unix()}
			})
			sleep(ctx, time.Second)
		}
	}
}
