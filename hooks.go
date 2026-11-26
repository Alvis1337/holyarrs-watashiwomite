package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"
)

// Job is one piece of work HolyArrs hands a provider hook.
type Job struct {
	ID      string          `json:"id"`
	Op      string          `json:"op"`
	Payload json.RawMessage `json:"payload"`
}

// Handler answers one job: data is sent back as the answer, err as its error.
type Handler func(ctx context.Context, j Job) (data any, err error)

// serveHook long-polls one hook until ctx ends. HolyArrs holds each poll open
// until work arrives (204 when none), so polling again at once is right; on
// errors it backs off, doubling up to a minute. Each job is answered in its
// own goroutine so a slow one never blocks the lane.
func (a *App) serveHook(ctx context.Context, hook string, handle Handler) {
	wait := time.Second
	for ctx.Err() == nil {
		var j Job
		err := a.ha.do(ctx, "GET", "/api/v1/plugin-hooks/"+hook, 0, nil, &j)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			if isStatus(err, http.StatusForbidden) {
				// Not granted (yet): the owner may still approve it.
				log.Printf("hook %s: %v; trying again in 5 minutes", hook, err)
				sleep(ctx, 5*time.Minute)
				continue
			}
			log.Printf("hook %s: %v", hook, err)
			sleep(ctx, wait)
			if wait < time.Minute {
				wait *= 2
			}
			continue
		}
		wait = time.Second
		if j.ID == "" { // 204: nothing waiting
			continue
		}
		go func(j Job) {
			jctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			data, herr := handle(jctx, j)
			answer := map[string]any{"job": j.ID}
			if herr != nil {
				answer["error"] = clip(herr.Error(), 300)
			} else if data != nil {
				answer["data"] = data
			}
			if err := a.ha.do(ctx, "POST", "/api/v1/plugin-hooks/"+hook, 0, answer, nil); err != nil && ctx.Err() == nil {
				log.Printf("hook %s: answering %s: %v", hook, j.Op, err)
			}
		}(j)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}
