package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// HA is a small client for HolyArrs' API, called as this plugin.
type HA struct {
	base  string
	token string
	http  *http.Client
}

func newHA(base, token string) *HA {
	return &HA{base: base, token: token, http: &http.Client{Timeout: 90 * time.Second}}
}

// APIError is a non-2xx answer from HolyArrs.
type APIError struct {
	Status int
	Msg    string
}

func (e *APIError) Error() string { return fmt.Sprintf("HolyArrs %d: %s", e.Status, e.Msg) }

func isStatus(err error, code int) bool {
	var e *APIError
	return errors.As(err, &e) && e.Status == code
}

// do calls one route. forUser > 0 acts for that linked person. out may be nil.
// 429 answers are retried after a pause, as HolyArrs asks.
func (h *HA) do(ctx context.Context, method, path string, forUser int64, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, h.base+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+h.token)
		req.Header.Set("Accept", "application/json")
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if forUser > 0 {
			req.Header.Set("X-Holyarrs-For-User", strconv.FormatInt(forUser, 10))
		}
		resp, err := h.http.Do(req)
		if err != nil {
			return err
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests && attempt < 4 {
			wait := 2 * time.Second << attempt
			if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 && s < 120 {
				wait = time.Duration(s) * time.Second
			}
			select {
			case <-time.After(wait):
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			var e struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(raw, &e)
			if e.Error == "" {
				e.Error = strings.TrimSpace(string(raw))
			}
			return &APIError{Status: resp.StatusCode, Msg: clip(e.Error, 300)}
		}
		if out != nil && len(raw) > 0 {
			return json.Unmarshal(raw, out)
		}
		return nil
	}
}

// ---- Library ----

type Ids struct {
	IMDb   string `json:"imdb,omitempty"`
	TMDB   string `json:"tmdb,omitempty"`
	TVDB   string `json:"tvdb,omitempty"`
	TVMaze string `json:"tvmaze,omitempty"`
}

type Title struct {
	ID           int64    `json:"id"`
	Kind         string   `json:"kind"` // movie, show, artist
	Name         string   `json:"name"`
	Year         int      `json:"year"`
	OtherNames   []string `json:"other_names"`
	Ids          Ids      `json:"ids"`
	KeepUpToDate bool     `json:"keep_up_to_date"`
	WhyAdded     string   `json:"why_added"`
}

func (h *HA) Titles(ctx context.Context) ([]Title, error) {
	var v struct {
		Titles []Title `json:"titles"`
	}
	err := h.do(ctx, "GET", "/api/v1/titles", 0, nil, &v)
	return v.Titles, err
}

// Season is HolyArrs' SeasonSummary.
type Season struct {
	Number       int    `json:"number"`
	Name         string `json:"name"`
	KeepUpToDate bool   `json:"keep_up_to_date"`
	Episodes     int    `json:"episodes"`
	Aired        int    `json:"aired"`
	InLibrary    int    `json:"in_library"`
	Missing      int    `json:"missing"`
	Downloading  int    `json:"downloading"`
	NotOutYet    int    `json:"not_out_yet"`
	Failed       int    `json:"failed"`
}

func (h *HA) Seasons(ctx context.Context, titleID int64) ([]Season, error) {
	var v struct {
		Seasons []Season `json:"seasons"`
	}
	err := h.do(ctx, "GET", fmt.Sprintf("/api/v1/titles/%d/seasons", titleID), 0, nil, &v)
	return v.Seasons, err
}

type Lookup struct {
	Name       string   `json:"name"`
	Year       int      `json:"year"`
	Ids        Ids      `json:"ids"`
	OtherNames []string `json:"other_names"`
	Language   string   `json:"original_language"`
	Genres     []string `json:"genres"`
	Poster     string   `json:"poster"`
	Overview   string   `json:"overview"`
	InLibrary  any      `json:"in_library"`
}

func (h *HA) LookupShows(ctx context.Context, term string) ([]Lookup, error) {
	var v struct {
		Shows []Lookup `json:"shows"`
	}
	err := h.do(ctx, "GET", "/api/v1/shows/lookup?term="+url.QueryEscape(term), 0, nil, &v)
	return v.Shows, err
}

func (h *HA) LookupMovies(ctx context.Context, term string) ([]Lookup, error) {
	var v struct {
		Movies []Lookup `json:"movies"`
	}
	err := h.do(ctx, "GET", "/api/v1/titles/lookup?term="+url.QueryEscape(term), 0, nil, &v)
	return v.Movies, err
}

// AddShow adds a show; the answer carries the new title's id under one of a
// few names, read loosely.
func (h *HA) AddShow(ctx context.Context, body map[string]any) (int64, error) {
	var v map[string]any
	if err := h.do(ctx, "POST", "/api/v1/shows", 0, body, &v); err != nil {
		return 0, err
	}
	return idFromAnswer(v), nil
}

func (h *HA) AddMovie(ctx context.Context, body map[string]any) (int64, error) {
	var v map[string]any
	if err := h.do(ctx, "POST", "/api/v1/titles", 0, body, &v); err != nil {
		return 0, err
	}
	return idFromAnswer(v), nil
}

func idFromAnswer(v map[string]any) int64 {
	if n := int64(intOf(v, "id", "title_id")); n > 0 {
		return n
	}
	for _, k := range []string{"title", "show", "movie"} {
		if m, ok := v[k].(map[string]any); ok {
			if n := int64(intOf(m, "id")); n > 0 {
				return n
			}
		}
	}
	return 0
}

func (h *HA) SetSeason(ctx context.Context, titleID int64, season int, keep bool) error {
	return h.do(ctx, "PUT", fmt.Sprintf("/api/v1/titles/%d/seasons/%d", titleID, season), 0, map[string]any{"keep_up_to_date": keep}, nil)
}

func (h *HA) SetKeep(ctx context.Context, titleID int64, keep bool) error {
	return h.do(ctx, "PUT", fmt.Sprintf("/api/v1/titles/%d", titleID), 0, map[string]any{"keep_up_to_date": keep}, nil)
}

func (h *HA) Search(ctx context.Context, titleID int64, season int) error {
	body := map[string]any{}
	if season > 0 {
		body["season"] = season
	}
	return h.do(ctx, "POST", fmt.Sprintf("/api/v1/titles/%d/search", titleID), 0, body, nil)
}

func (h *HA) Refresh(ctx context.Context, titleID int64) error {
	return h.do(ctx, "POST", fmt.Sprintf("/api/v1/titles/%d/refresh", titleID), 0, map[string]any{}, nil)
}

// Delete removes a title from the Library. Files go to HolyArrs' holding
// folder only with deleteFiles; HolyArrs never touches files it did not import.
func (h *HA) Delete(ctx context.Context, titleID int64, deleteFiles bool) error {
	return h.do(ctx, "POST", fmt.Sprintf("/api/v1/titles/%d/delete", titleID), 0,
		map[string]any{"apply": true, "delete_files": deleteFiles}, nil)
}

// DownloadsOf is the ids of the Downloads HolyArrs holds for one title.
func (h *HA) DownloadsOf(ctx context.Context, titleID int64) ([]int64, error) {
	var v struct {
		Downloads []struct {
			ID      int64 `json:"id"`
			TitleID int64 `json:"title_id"`
		} `json:"downloads"`
	}
	if err := h.do(ctx, "GET", "/api/v1/downloads/view?limit=1000", 0, nil, &v); err != nil {
		return nil, err
	}
	var out []int64
	for _, d := range v.Downloads {
		if d.ID > 0 && d.TitleID == titleID {
			out = append(out, d.ID)
		}
	}
	return out, nil
}

// RemoveDownload takes a Download out of the Downloader with its data, and
// neither turns the release down nor searches again.
func (h *HA) RemoveDownload(ctx context.Context, id int64) error {
	return h.do(ctx, "POST", fmt.Sprintf("/api/v1/downloads/%d/remove", id), 0,
		map[string]any{"delete_files": true, "turn_down": false, "search_again": false}, nil)
}

type Folder struct {
	ID    int64  `json:"id"`
	Path  string `json:"path"`
	Kind  string `json:"kind"`
	Label string `json:"label"`
}

func (h *HA) Folders(ctx context.Context) ([]Folder, error) {
	var v struct {
		Folders []Folder `json:"library_folders"`
	}
	err := h.do(ctx, "GET", "/api/v1/library-folders", 0, nil, &v)
	return v.Folders, err
}

type Rules struct {
	ID    int64    `json:"id"`
	Name  string   `json:"name"`
	Kinds []string `json:"kinds"`
}

func (h *HA) PickRules(ctx context.Context) ([]Rules, error) {
	var v struct {
		Rules []Rules `json:"pick_rules"`
	}
	err := h.do(ctx, "GET", "/api/v1/pick-rules", 0, nil, &v)
	return v.Rules, err
}

// ---- Requests, for linked people ----

func (h *HA) Ask(ctx context.Context, userID int64, body map[string]any) error {
	return h.do(ctx, "POST", "/api/v1/asks", userID, body, nil)
}

type Link struct {
	UserID   int64  `json:"user_id"`
	External string `json:"external"`
	Created  string `json:"created_at"`
}

func (h *HA) Links(ctx context.Context) ([]Link, error) {
	var v struct {
		Links []Link `json:"links"`
	}
	err := h.do(ctx, "GET", "/api/v1/plugin-hooks/links", 0, nil, &v)
	return v.Links, err
}

func (h *HA) Unlink(ctx context.Context, userID int64) error {
	return h.do(ctx, "DELETE", fmt.Sprintf("/api/v1/plugin-hooks/links/%d", userID), 0, nil, nil)
}

func (h *HA) LinkCode(ctx context.Context, external string) (string, time.Time, error) {
	var v struct {
		Code    string    `json:"code"`
		Expires time.Time `json:"expires"`
	}
	err := h.do(ctx, "POST", "/api/v1/plugin-hooks/link", 0, map[string]any{"external": external}, &v)
	return v.Code, v.Expires, err
}

type Person struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (h *HA) Users(ctx context.Context) ([]Person, error) {
	var v struct {
		Users []Person `json:"users"`
	}
	err := h.do(ctx, "GET", "/api/v1/plugin-hooks/users", 0, nil, &v)
	return v.Users, err
}

// ---- One-shot hooks ----

func (h *HA) SetWidget(ctx context.Context, c Card) error {
	return h.do(ctx, "PUT", "/api/v1/plugin-hooks/home-widget", 0, c, nil)
}

func (h *HA) DeclarePages(ctx context.Context, pages []map[string]string) error {
	return h.do(ctx, "PUT", "/api/v1/plugin-hooks/pages", 0, pages, nil)
}

func (h *HA) Notify(ctx context.Context, subject, text string) error {
	return h.do(ctx, "POST", "/api/v1/plugin-hooks/notify", 0, map[string]string{"subject": clip(subject, 100), "text": clip(text, 1000)}, nil)
}

// ---- loose JSON helpers ----

func intOf(m map[string]any, keys ...string) int {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return int(v)
		case string:
			if n, err := strconv.Atoi(v); err == nil {
				return n
			}
		case map[string]any:
			if n := intOf(v, "total", "count"); n > 0 {
				return n
			}
		}
	}
	return 0
}

func boolOf(m map[string]any, key string) bool {
	b, _ := m[key].(bool)
	return b
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
