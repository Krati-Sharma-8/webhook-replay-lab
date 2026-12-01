package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/rand"
	"net/http"
	"strings"
	"time"
)

type app struct {
	store
	secret  []byte
	base    string
	secure  bool
	slots   chan struct{}
	streams chan struct{}
}

func client(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

var outbound = client(1100 * time.Millisecond)

func (a *app) deliver(ctx context.Context, j job) result {
	req, err := http.NewRequestWithContext(ctx, "POST", a.base+"/internal/shipping", bytes.NewReader(j.raw))
	if err != nil {
		return result{state: "retry", outcome: "ambiguous", detail: "Request setup failed"}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Delivery-ID", j.id)
	req.Header.Set("Authorization", a.internalAuth("shipping", j.id, j.raw))
	resp, err := outbound.Do(req)
	if err != nil {
		return result{state: "retry", outcome: "ambiguous", detail: "No complete HTTP response before transport deadline"}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1025))
	if err != nil || len(b) > 1024 {
		return result{state: "retry", outcome: "ambiguous", status: resp.StatusCode, detail: "Incomplete or oversized response"}
	}
	r := result{state: "permanent", outcome: "rejected", status: resp.StatusCode, detail: strings.TrimSpace(string(b))}
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		var label struct{ ID string }
		if json.Unmarshal(b, &label) == nil && label.ID != "" {
			r.state = "delivered"
			r.outcome = "success"
		} else {
			r.state = "retry"
			r.outcome = "ambiguous"
		}
	case resp.StatusCode == 408 || resp.StatusCode == 429 || resp.StatusCode >= 500:
		r.state = "retry"
		r.outcome = "HTTP failure"
	}
	return r
}
func (a *app) runOne(ctx context.Context, afterResponse func()) error {
	j, err := a.claim(ctx)
	if err != nil {
		return err
	}
	r := a.deliver(ctx, j)
	if afterResponse != nil {
		afterResponse()
	}
	delay := time.Duration(1<<(j.n-1))*time.Second + time.Duration(rand.Intn(251))*time.Millisecond
	return a.finish(ctx, j, r, delay)
}
func (a *app) work(ctx context.Context) {
	for ctx.Err() == nil {
		err := a.runOne(ctx, nil)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			slog.Error("worker iteration failed", "error_type", fmtType(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
}
