package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MAL's addresses; vars only so tests can point them at a fake.
var (
	malAuthURL  = "https://myanimelist.net/v1/oauth2/authorize"
	malTokenURL = "https://myanimelist.net/v1/oauth2/token"
	malAPI      = "https://api.myanimelist.net/v2"
)

const malFields = "list_status,num_episodes,media_type,mean,alternative_titles,start_season,main_picture,status"

// MALStatuses are MAL's list statuses, in the order the page shows them.
var MALStatuses = []string{"watching", "plan_to_watch", "completed", "on_hold", "dropped"}

// MALEntry is one anime on someone's MAL list.
type MALEntry struct {
	ID          int      `json:"id"`
	Title       string   `json:"title"`
	English     string   `json:"en,omitempty"`
	Japanese    string   `json:"ja,omitempty"`
	Synonyms    []string `json:"synonyms,omitempty"`
	Picture     string   `json:"picture,omitempty"`
	MediaType   string   `json:"media_type"` // tv, ona, ova, special, movie, music, tv_special, pv, cm
	Episodes    int      `json:"episodes"`
	Mean        float64  `json:"mean,omitempty"`
	Year        int      `json:"year,omitempty"`
	AirStatus   string   `json:"air_status,omitempty"`
	Status      string   `json:"status"` // the person's list status
	Score       int      `json:"score"`
	Watched     int      `json:"watched"`
	Rewatching  bool     `json:"rewatching,omitempty"`
	ListUpdated string   `json:"list_updated,omitempty"`
}

// Names is every name the entry is known by, main title first.
func (e MALEntry) Names() []string {
	out := []string{e.Title}
	for _, n := range append([]string{e.English, e.Japanese}, e.Synonyms...) {
		if strings.TrimSpace(n) != "" {
			out = append(out, n)
		}
	}
	return out
}

type malToken struct {
	Access  string    `json:"access_token"`
	Refresh string    `json:"refresh_token"`
	Expires time.Time `json:"expires"`
	User    string    `json:"user"`
}

type malPending struct {
	Verifier string    `json:"verifier"`
	State    string    `json:"state"`
	Started  time.Time `json:"started"`
}

// MAL talks to MyAnimeList. The owner signs in with OAuth (PKCE, plain, the
// only kind MAL offers); linked people's public lists are read with the
// Client ID alone.
type MAL struct {
	clientID, secret, redirect string
	dir                        string
	http                       *http.Client

	mu      sync.Mutex
	tok     *malToken
	pending *malPending
}

func newMAL(cfg Config) *MAL {
	m := &MAL{clientID: cfg.MALClientID, secret: cfg.MALClientSecret, redirect: cfg.MALRedirectURI,
		dir: cfg.DataDir, http: &http.Client{Timeout: 60 * time.Second}}
	var t malToken
	if readJSON(filepath.Join(m.dir, "mal-token.json"), &t) == nil && t.Refresh != "" {
		m.tok = &t
	}
	var p malPending
	if readJSON(filepath.Join(m.dir, "mal-pending.json"), &p) == nil && p.Verifier != "" {
		m.pending = &p
	}
	return m
}

func (m *MAL) Configured() bool { return m.clientID != "" }

// SignedIn is the MAL user name, or "" when not signed in.
func (m *MAL) SignedIn() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tok == nil {
		return ""
	}
	return m.tok.User
}

func randomText(n int) string {
	const abc = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~"
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = abc[int(b[i])%len(abc)]
	}
	return string(b)
}

// StartLogin makes a new sign-in address. The verifier is kept on disk so a
// restart (saving settings) between the two steps does not lose it.
func (m *MAL) StartLogin() (string, error) {
	if !m.Configured() {
		return "", errors.New("add your MAL Client ID in the plugin settings first")
	}
	p := &malPending{Verifier: randomText(96), State: randomText(24), Started: time.Now().UTC()}
	if err := writeJSON(filepath.Join(m.dir, "mal-pending.json"), p); err != nil {
		return "", err
	}
	m.mu.Lock()
	m.pending = p
	m.mu.Unlock()
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {m.clientID},
		"code_challenge":        {p.Verifier},
		"code_challenge_method": {"plain"},
		"state":                 {p.State},
		"redirect_uri":          {m.redirect},
	}
	return malAuthURL + "?" + q.Encode(), nil
}

// codeFrom takes what the owner pasted: the whole address MAL sent them to,
// or just the code.
func codeFrom(pasted, wantState string) (string, error) {
	pasted = strings.TrimSpace(pasted)
	if pasted == "" {
		return "", errors.New("paste the address MAL sent you to")
	}
	if strings.Contains(pasted, "code=") {
		raw := pasted
		if i := strings.Index(raw, "?"); i >= 0 {
			raw = raw[i+1:]
		}
		if i := strings.Index(raw, "#"); i >= 0 {
			raw = raw[:i]
		}
		q, err := url.ParseQuery(raw)
		if err != nil {
			return "", errors.New("that address could not be read")
		}
		if e := q.Get("error"); e != "" {
			return "", fmt.Errorf("MAL said: %s", clip(e, 80))
		}
		if s := q.Get("state"); s != "" && wantState != "" && s != wantState {
			return "", errors.New("that address is from an older sign-in; start again")
		}
		pasted = q.Get("code")
	}
	if pasted == "" || strings.ContainsAny(pasted, " <>\"'") {
		return "", errors.New("no code found in what you pasted")
	}
	return pasted, nil
}

// FinishLogin swaps the pasted code for tokens and learns the user name.
func (m *MAL) FinishLogin(ctx context.Context, pasted string) (string, error) {
	m.mu.Lock()
	p := m.pending
	m.mu.Unlock()
	if p == nil {
		return "", errors.New("start the MAL sign-in first")
	}
	if time.Since(p.Started) > time.Hour {
		return "", errors.New("that sign-in is over an hour old; start again")
	}
	code, err := codeFrom(pasted, p.State)
	if err != nil {
		return "", err
	}
	form := url.Values{
		"client_id":     {m.clientID},
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {m.redirect},
		"code_verifier": {p.Verifier},
	}
	tok, err := m.tokenCall(ctx, form)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	m.tok = tok
	m.pending = nil
	m.mu.Unlock()
	var me struct {
		Name string `json:"name"`
	}
	if err := m.get(ctx, malAPI+"/users/@me", true, &me); err != nil {
		return "", fmt.Errorf("signed in, but reading your MAL profile failed: %w", err)
	}
	m.mu.Lock()
	m.tok.User = me.Name
	t := *m.tok
	m.mu.Unlock()
	_ = os.Remove(filepath.Join(m.dir, "mal-pending.json"))
	return me.Name, writeJSON(filepath.Join(m.dir, "mal-token.json"), t)
}

func (m *MAL) Logout() {
	m.mu.Lock()
	m.tok = nil
	m.mu.Unlock()
	_ = os.Remove(filepath.Join(m.dir, "mal-token.json"))
}

func (m *MAL) tokenCall(ctx context.Context, form url.Values) (*malToken, error) {
	if m.secret != "" {
		form.Set("client_secret", m.secret)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", malTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := m.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("MAL sign-in: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var v struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Expires int    `json:"expires_in"`
		Error   string `json:"error"`
		Message string `json:"message"`
		Hint    string `json:"hint"`
	}
	_ = json.Unmarshal(raw, &v)
	if resp.StatusCode != 200 || v.Access == "" {
		msg := strings.TrimSpace(strings.Join([]string{v.Error, v.Message, v.Hint}, " "))
		if msg == "" {
			msg = resp.Status
		}
		return nil, fmt.Errorf("MAL refused the sign-in: %s", clip(msg, 200))
	}
	return &malToken{Access: v.Access, Refresh: v.Refresh, Expires: time.Now().Add(time.Duration(v.Expires) * time.Second).UTC()}, nil
}

// access is a fresh access token, refreshed when it is near its end.
func (m *MAL) access(ctx context.Context) (string, error) {
	m.mu.Lock()
	t := m.tok
	m.mu.Unlock()
	if t == nil {
		return "", errors.New("not signed in to MAL")
	}
	if time.Until(t.Expires) > 5*time.Minute {
		return t.Access, nil
	}
	nt, err := m.tokenCall(ctx, url.Values{"client_id": {m.clientID}, "grant_type": {"refresh_token"}, "refresh_token": {t.Refresh}})
	if err != nil {
		return "", fmt.Errorf("MAL sign-in ran out, sign in again: %w", err)
	}
	nt.User = t.User
	if nt.Refresh == "" {
		nt.Refresh = t.Refresh
	}
	m.mu.Lock()
	m.tok = nt
	m.mu.Unlock()
	return nt.Access, writeJSON(filepath.Join(m.dir, "mal-token.json"), nt)
}

// get reads one MAL API address; signed uses the owner's sign-in, otherwise
// the Client ID header (public data only). MAL's own rate limit answers 403
// or 429; those are waited out a little.
func (m *MAL) get(ctx context.Context, u string, signed bool, out any) error {
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return err
		}
		if signed {
			tok, err := m.access(ctx)
			if err != nil {
				return err
			}
			req.Header.Set("Authorization", "Bearer "+tok)
		} else {
			if !m.Configured() {
				return errors.New("add your MAL Client ID in the plugin settings first")
			}
			req.Header.Set("X-MAL-CLIENT-ID", m.clientID)
		}
		resp, err := m.http.Do(req)
		if err != nil {
			return err
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		if (resp.StatusCode == 429 || resp.StatusCode >= 500) && attempt < 3 {
			sleep(ctx, time.Duration(3<<attempt)*time.Second)
			continue
		}
		if resp.StatusCode == 404 {
			return errNotFound
		}
		if resp.StatusCode != 200 {
			var e struct {
				Error   string `json:"error"`
				Message string `json:"message"`
			}
			_ = json.Unmarshal(raw, &e)
			return fmt.Errorf("MAL %d %s", resp.StatusCode, clip(strings.TrimSpace(e.Error+" "+e.Message), 120))
		}
		return json.Unmarshal(raw, out)
	}
}

var errNotFound = errors.New("not found")

type malNode struct {
	ID      int    `json:"id"`
	Title   string `json:"title"`
	Picture struct {
		Medium string `json:"medium"`
		Large  string `json:"large"`
	} `json:"main_picture"`
	Alt struct {
		Synonyms []string `json:"synonyms"`
		En       string   `json:"en"`
		Ja       string   `json:"ja"`
	} `json:"alternative_titles"`
	MediaType string  `json:"media_type"`
	Episodes  int     `json:"num_episodes"`
	Mean      float64 `json:"mean"`
	Status    string  `json:"status"`
	Season    struct {
		Year int `json:"year"`
	} `json:"start_season"`
}

type malListPage struct {
	Data []struct {
		Node   malNode `json:"node"`
		Status struct {
			Status     string `json:"status"`
			Score      int    `json:"score"`
			Watched    int    `json:"num_episodes_watched"`
			Rewatching bool   `json:"is_rewatching"`
			Updated    string `json:"updated_at"`
		} `json:"list_status"`
	} `json:"data"`
	Paging struct {
		Next string `json:"next"`
	} `json:"paging"`
}

// List reads a whole anime list: the owner's own ("" user, signed in) or a
// linked person's public one. Only entries whose status is in want come back.
func (m *MAL) List(ctx context.Context, user string, want []string) ([]MALEntry, error) {
	signed := user == ""
	who := "@me"
	if !signed {
		who = url.PathEscape(user)
	}
	u := fmt.Sprintf("%s/users/%s/animelist?fields=%s&limit=1000&nsfw=true", malAPI, who, malFields)
	keep := map[string]bool{}
	for _, s := range want {
		keep[s] = true
	}
	var out []MALEntry
	for page := 0; u != "" && page < 50; page++ {
		var p malListPage
		if err := m.get(ctx, u, signed, &p); err != nil {
			if errors.Is(err, errNotFound) && !signed {
				return nil, fmt.Errorf("MAL has no public list for %q", user)
			}
			return nil, err
		}
		for _, d := range p.Data {
			if len(keep) > 0 && !keep[d.Status.Status] {
				continue
			}
			n := d.Node
			pic := n.Picture.Medium
			if pic == "" {
				pic = n.Picture.Large
			}
			out = append(out, MALEntry{
				ID: n.ID, Title: n.Title, English: n.Alt.En, Japanese: n.Alt.Ja, Synonyms: n.Alt.Synonyms,
				Picture: pic, MediaType: n.MediaType, Episodes: n.Episodes, Mean: n.Mean, Year: n.Season.Year,
				AirStatus: n.Status, Status: d.Status.Status, Score: d.Status.Score, Watched: d.Status.Watched,
				Rewatching: d.Status.Rewatching, ListUpdated: d.Status.Updated,
			})
		}
		u = p.Paging.Next
		if u != "" && !strings.HasPrefix(u, malAPI+"/") {
			return nil, errors.New("MAL sent a next page on another site")
		}
	}
	return out, nil
}

// CheckUser says whether a MAL user has a public anime list.
func (m *MAL) CheckUser(ctx context.Context, user string) error {
	var p malListPage
	err := m.get(ctx, fmt.Sprintf("%s/users/%s/animelist?limit=1", malAPI, url.PathEscape(user)), false, &p)
	if errors.Is(err, errNotFound) {
		return fmt.Errorf("MAL has no public anime list for %q (it may be private)", user)
	}
	return err
}

// Anime reads one anime's public details (for the community score).
func (m *MAL) Anime(ctx context.Context, id int) (malNode, int, error) {
	var v struct {
		malNode
		Users int `json:"num_scoring_users"`
	}
	err := m.get(ctx, fmt.Sprintf("%s/anime/%d?fields=mean,num_scoring_users,media_type,num_episodes,main_picture,alternative_titles,start_season", malAPI, id), false, &v)
	return v.malNode, v.Users, err
}

// UpdateStatus changes the owner's list entry. Zero values are left alone
// except status, which must be one of MALStatuses.
func (m *MAL) UpdateStatus(ctx context.Context, id int, status string, score, watched int) error {
	ok := false
	for _, s := range MALStatuses {
		ok = ok || s == status
	}
	if !ok {
		return fmt.Errorf("%q is not a MAL status", status)
	}
	form := url.Values{"status": {status}}
	if score >= 1 && score <= 10 {
		form.Set("score", strconv.Itoa(score))
	}
	if watched > 0 {
		form.Set("num_watched_episodes", strconv.Itoa(watched))
	}
	tok, err := m.access(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "PATCH", fmt.Sprintf("%s/anime/%d/my_list_status", malAPI, id), strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := m.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("MAL refused the change (%d): %s", resp.StatusCode, clip(strings.TrimSpace(string(b)), 160))
	}
	return nil
}

// Picture fetches a poster from MAL's image host, for the page (which may
// only load its own files).
func (m *MAL) Picture(ctx context.Context, u string) ([]byte, error) {
	pu, err := url.Parse(u)
	if err != nil || pu.Scheme != "https" || pu.Host != "cdn.myanimelist.net" {
		return nil, errors.New("not a MAL picture")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("picture %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 2<<20))
}
