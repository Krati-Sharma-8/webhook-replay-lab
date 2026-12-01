package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	_ "github.com/lib/pq"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"
)

func main() {
	if err := start(); err != nil {
		slog.Error("startup failed", "error_type", fmtType(err))
		os.Exit(1)
	}
}
func fmtType(err error) string { return fmt.Sprintf("%T", err) }
func start() error {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	db, err := sql.Open("postgres", os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(16)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if len(os.Args) != 2 {
		return errors.New("expected migrate, web or worker")
	}
	if os.Args[1] == "migrate" {
		tx, e := db.BeginTx(ctx, nil)
		if e != nil {
			return e
		}
		defer tx.Rollback()
		if _, e = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(173803)"); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, migration); e != nil {
			return e
		}
		return tx.Commit()
	}
	secret := os.Getenv("SIGNING_SECRET")
	if len(secret) < 32 {
		return errors.New("SIGNING_SECRET requires 32 characters")
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	base := os.Getenv("INTERNAL_BASE_URL")
	if base == "" {
		base = "http://127.0.0.1:" + port
	}
	a := app{store: store{db, 4 * time.Second}, base: strings.TrimRight(base, "/"), secret: []byte(secret), secure: os.Getenv("COOKIE_SECURE") != "false", slots: make(chan struct{}, 96), streams: make(chan struct{}, 32)}
	if os.Args[1] == "worker" {
		a.work(ctx)
		return nil
	}
	if os.Args[1] != "web" {
		return errors.New("invalid role")
	}
	srv := http.Server{Addr: ":" + port, Handler: a.routes(), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 6 * time.Second, IdleTimeout: 35 * time.Second, MaxHeaderBytes: 8192, BaseContext: nil}
	go func() {
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				_, e := db.ExecContext(ctx, "DELETE FROM sessions WHERE created<now()-interval '1 day'")
				if e != nil {
					slog.Warn("retention sweep failed")
				}
			}
		}
	}()
	stopped := make(chan struct{})
	go func() {
		<-ctx.Done()
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_ = srv.Shutdown(c)
		close(stopped)
	}()
	err = srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		<-stopped
		return nil
	}
	return err
}
func token() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func sign(key, b []byte) string {
	m := hmac.New(sha256.New, key)
	m.Write(b)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}
func (a *app) internalAuth(purpose, id string, b []byte) string {
	return sign(a.secret, append([]byte(purpose+"\x00"+id+"\x00"), b...))
}
func sidFrom(c string) string { v := sha256.Sum256([]byte(c)); return hex.EncodeToString(v[:]) }
func reply(w http.ResponseWriter, c int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(c)
	_ = json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, err error) {
	code := 500
	msg := "Database operation failed"
	switch {
	case errors.Is(err, sql.ErrNoRows):
		code = 404
		msg = "Record unavailable"
	case errors.Is(err, errConflict), errors.Is(err, errState):
		code = 409
		msg = err.Error()
	case errors.Is(err, errLimit):
		code = 429
		msg = err.Error()
	}
	reply(w, code, map[string]string{"error": msg})
}
func (a *app) sid(r *http.Request) (string, error) {
	c, err := r.Cookie("lab")
	if err != nil || len(c.Value) != 48 {
		return "", sql.ErrNoRows
	}
	id := sidFrom(c.Value)
	var ok bool
	err = a.db.QueryRowContext(r.Context(), "SELECT true FROM sessions WHERE id=$1 AND created>now()-interval '1 day'", id).Scan(&ok)
	return id, err
}
func (a *app) session(w http.ResponseWriter, r *http.Request) {
	if _, err := a.sid(r); err == nil {
		reply(w, 200, true)
		return
	}
	value := token()
	tx, e := a.db.BeginTx(r.Context(), nil)
	if e != nil {
		fail(w, e)
		return
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(r.Context(), "SELECT pg_advisory_xact_lock(173804)"); e != nil {
		fail(w, e)
		return
	}
	var allowed bool
	e = tx.QueryRowContext(r.Context(), "SELECT count(*)<1000 AND count(*) FILTER(WHERE created>now()-interval '1 minute')<60 FROM sessions").Scan(&allowed)
	if e != nil {
		fail(w, e)
		return
	}
	if !allowed {
		fail(w, errLimit)
		return
	}
	_, e = tx.ExecContext(r.Context(), "INSERT INTO sessions(id) VALUES($1)", sidFrom(value))
	if e == nil {
		e = tx.Commit()
	}
	if e != nil {
		fail(w, e)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "lab", Value: value, Path: "/", Secure: a.secure, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 86400})
	reply(w, 201, true)
}
func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, true) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		var ok bool
		if e := a.db.QueryRowContext(r.Context(), "SELECT to_regclass('deliveries') IS NOT NULL").Scan(&ok); e != nil || !ok {
			reply(w, 503, false)
			return
		}
		reply(w, 200, true)
	})
	mux.HandleFunc("POST /api/session", a.session)
	mux.HandleFunc("POST /internal/shipping", a.shipping)
	scoped := func(pattern string, f func(http.ResponseWriter, *http.Request, string)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			sid, e := a.sid(r)
			if e != nil {
				fail(w, e)
				return
			}
			f(w, r, sid)
		})
	}
	scoped("POST /api/ingest", a.ingest)
	scoped("POST /api/demo/{mode}", a.demo)
	scoped("GET /api/state", a.state)
	scoped("GET /api/live", a.live)
	scoped("POST /api/restore/{id}", func(w http.ResponseWriter, r *http.Request, sid string) {
		var id string
		e := a.db.QueryRowContext(r.Context(), "UPDATE events e SET mode='restored' WHERE e.id::text=$1 AND session_id=$2 AND mode IN ('failure','restored') AND EXISTS(SELECT 1 FROM deliveries WHERE event_id=e.id AND state='exhausted' AND parent IS NULL) RETURNING id", r.PathValue("id"), sid).Scan(&id)
		if e != nil {
			fail(w, e)
			return
		}
		reply(w, 200, true)
	})
	scoped("POST /api/replay/{id}", func(w http.ResponseWriter, r *http.Request, sid string) {
		key := r.Header.Get("Idempotency-Key")
		id := r.PathValue("id")
		if !ident.MatchString(key) || !uuid.MatchString(id) {
			reply(w, 400, "invalid operation key or delivery ID")
			return
		}
		child, e := a.replay(r.Context(), sid, id, key)
		if e != nil {
			fail(w, e)
			return
		}
		reply(w, 200, map[string]string{"id": child})
	})
	mux.Handle("GET /", http.FileServer(http.Dir("web/dist")))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := token()[:16]
		w.Header().Set("X-Request-ID", id)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'")
		if r.Method == "POST" && r.Header.Get("Origin") != "" {
			u, e := url.Parse(r.Header.Get("Origin"))
			if e != nil || u.Host != r.Host {
				reply(w, 403, "invalid origin")
				return
			}
		}
		select {
		case a.slots <- struct{}{}:
			defer func() { <-a.slots }()
		default:
			fail(w, errLimit)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		start := time.Now()
		if r.URL.Path != "/api/live" {
			http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Second))
		}
		mux.ServeHTTP(w, r)
		slog.Info("request", "id", id, "route", r.Pattern, "duration_ms", time.Since(start).Milliseconds())
	})
}

var ident = regexp.MustCompile("^[a-zA-Z0-9_-]{1,80}$")
var uuid = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

type order struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Order string `json:"order"`
}

func (a *app) ingest(w http.ResponseWriter, r *http.Request, sid string) {
	b, e := io.ReadAll(r.Body)
	if e != nil {
		reply(w, 413, "body exceeds limit")
		return
	}
	if !hmac.Equal([]byte(r.Header.Get("X-Store-Signature")), []byte(sign(a.secret, b))) {
		reply(w, 401, "invalid signature")
		return
	}
	var p order
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if !json.Valid(b) || dec.Decode(&p) != nil || !ident.MatchString(p.ID) || !ident.MatchString(p.Order) || p.Type != "order.created" {
		reply(w, 400, "invalid order.created payload")
		return
	}
	mode := "duplicate"
	if m := r.Header.Get("X-Demo-Mode"); m != "" {
		if (m != "failure" && m != "lost" && m != "duplicate") || !hmac.Equal([]byte(r.Header.Get("Authorization")), []byte(a.internalAuth("simulator", m+sid, b))) {
			reply(w, 403, "invalid simulator mode")
			return
		}
		mode = m
	}
	id, status, e := a.accept(r.Context(), sid, p.ID, mode, b)
	if e != nil {
		fail(w, e)
		return
	}
	reply(w, status, map[string]string{"id": id})
}

var sender = client(3 * time.Second)

func (a *app) demo(w http.ResponseWriter, r *http.Request, sid string) {
	mode := r.PathValue("mode")
	if mode != "failure" && mode != "duplicate" && mode != "lost" {
		reply(w, 404, "unknown scenario")
		return
	}
	key := token()[:10]
	b, _ := json.Marshal(order{"evt-" + key, "order.created", "ORD-" + strings.ToUpper(key[:6])})
	c, _ := r.Cookie("lab")
	n := 1
	if mode == "duplicate" {
		n = 2
	}
	var ack json.RawMessage
	for i := 0; i < n; i++ {
		req, e := http.NewRequestWithContext(r.Context(), "POST", a.base+"/api/ingest", bytes.NewReader(b))
		if e != nil {
			reply(w, 500, "sender unavailable")
			return
		}
		req.AddCookie(c)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Store-Signature", sign(a.secret, b))
		req.Header.Set("X-Demo-Mode", mode)
		req.Header.Set("Authorization", a.internalAuth("simulator", mode+sid, b))
		res, e := sender.Do(req)
		if e != nil {
			reply(w, 503, "sender unavailable")
			return
		}
		ack, e = io.ReadAll(io.LimitReader(res.Body, 1024))
		res.Body.Close()
		if e != nil || !json.Valid(ack) {
			reply(w, 502, "invalid acknowledgement")
			return
		}
		if res.StatusCode >= 300 {
			reply(w, res.StatusCode, ack)
			return
		}
	}
	reply(w, 200, ack)
}
func (a *app) shipping(w http.ResponseWriter, r *http.Request) {
	id := r.Header.Get("X-Delivery-ID")
	b, e := io.ReadAll(r.Body)
	if e != nil || !uuid.MatchString(id) || !hmac.Equal([]byte(r.Header.Get("Authorization")), []byte(a.internalAuth("shipping", id, b))) {
		reply(w, 403, "unauthorized delivery")
		return
	}
	ctx := r.Context()
	tx, e := a.db.BeginTx(ctx, nil)
	if e != nil {
		fail(w, e)
		return
	}
	defer tx.Rollback()
	var mode, sid string
	e = tx.QueryRowContext(ctx, "SELECT e.mode,e.session_id FROM deliveries d JOIN events e ON e.id=d.event_id WHERE d.id=$1 AND e.raw=$2 FOR SHARE OF e", id, b).Scan(&mode, &sid)
	if e != nil {
		fail(w, e)
		return
	}
	if mode == "failure" {
		reply(w, 503, map[string]string{"error": "Shipping app is unavailable"})
		return
	}
	var label string
	var created time.Time
	e = tx.QueryRowContext(ctx, "INSERT INTO labels(session_id,delivery_id) VALUES($1,$2) ON CONFLICT DO NOTHING RETURNING id,created", sid, id).Scan(&label, &created)
	first := e == nil
	if errors.Is(e, sql.ErrNoRows) {
		e = tx.QueryRowContext(ctx, "SELECT id,created FROM labels WHERE session_id=$1 AND delivery_id=$2", sid, id).Scan(&label, &created)
	}
	if e == nil {
		e = tx.Commit()
	}
	if e != nil {
		fail(w, e)
		return
	}
	if mode == "lost" && first {
		select {
		case <-ctx.Done():
			return
		case <-time.After(2200 * time.Millisecond):
		}
	}
	reply(w, 200, map[string]any{"id": label, "created": created})
}
func (a *app) snapshot(ctx context.Context, sid string) ([]byte, error) {
	var b []byte
	e := a.db.QueryRowContext(ctx, snapshotQuery, sid).Scan(&b)
	return b, e
}
func (a *app) state(w http.ResponseWriter, r *http.Request, sid string) {
	b, e := a.snapshot(r.Context(), sid)
	if e != nil {
		fail(w, e)
		return
	}
	reply(w, 200, json.RawMessage(b))
}
func (a *app) live(w http.ResponseWriter, r *http.Request, sid string) {
	select {
	case a.streams <- struct{}{}:
		defer func() { <-a.streams }()
	default:
		fail(w, errLimit)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	ctl := http.NewResponseController(w)
	var previous []byte
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		b, e := a.snapshot(ctx, sid)
		if e != nil {
			return
		}
		if !bytes.Equal(previous, b) {
			var compact bytes.Buffer
			if json.Compact(&compact, b) != nil {
				return
			}
			ctl.SetWriteDeadline(time.Now().Add(3 * time.Second))
			if _, e = fmt.Fprintf(w, "retry: 500\ndata: %s\n\n", compact.Bytes()); e != nil {
				return
			}
			if ctl.Flush() != nil {
				return
			}
			previous = b
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
