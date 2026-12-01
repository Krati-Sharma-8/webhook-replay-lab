package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func lab(t *testing.T) (*app, string) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Fatal("TEST_DATABASE_URL is required (use make test or make crash-demo)")
	}
	db, e := sql.Open("postgres", dsn)
	require(t, e)
	name := "lab_" + token()[:16]
	_, e = db.Exec("CREATE SCHEMA " + name)
	require(t, e)
	t.Cleanup(func() {
		_, e := db.Exec("DROP SCHEMA " + name + " CASCADE")
		if e != nil {
			t.Error(e)
		}
		db.Close()
	})
	u, e := url.Parse(dsn)
	require(t, e)
	q := u.Query()
	q.Set("search_path", name)
	u.RawQuery = q.Encode()
	pool, e := sql.Open("postgres", u.String())
	require(t, e)
	t.Cleanup(func() { pool.Close() })
	_, e = pool.Exec(migration)
	require(t, e)
	secret := make([]byte, 32)
	_, e = rand.Read(secret)
	require(t, e)
	a := &app{store: store{pool, 4 * time.Second}, secret: secret, slots: make(chan struct{}, 32), streams: make(chan struct{}, 8)}
	srv := httptest.NewServer(a.routes())
	a.base = srv.URL
	t.Cleanup(srv.Close)
	return a, u.String()
}
func newSession(t *testing.T, a *app) string {
	t.Helper()
	sid := token()
	_, e := a.db.Exec("INSERT INTO sessions(id)VALUES($1)", sid)
	require(t, e)
	return sid
}
func scalar[T any](t *testing.T, db *sql.DB, q string, args ...any) T {
	t.Helper()
	var v T
	require(t, db.QueryRow(q, args...).Scan(&v))
	return v
}
func seed(t *testing.T, a *app, sid, mode string) string {
	t.Helper()
	v := order{token(), "order.created", "order-123"}
	b, _ := json.Marshal(v)
	id, _, e := a.accept(context.Background(), sid, v.ID, mode, b)
	require(t, e)
	return id
}
func TestIngestion(t *testing.T) {
	a, _ := lab(t)
	sid := newSession(t, a)
	ctx := context.Background()
	_, e := a.db.Exec("ALTER TABLE deliveries ADD CONSTRAINT force_rollback CHECK(false)")
	require(t, e)
	if _, _, e = a.accept(ctx, sid, "event", "duplicate", []byte("{}")); e == nil {
		t.Fatal("expected job insertion failure")
	}
	if n := scalar[int](t, a.db, "SELECT count(*) FROM events"); n != 0 {
		t.Fatal("partial ingest", n)
	}
	_, e = a.db.Exec("ALTER TABLE deliveries DROP CONSTRAINT force_rollback")
	require(t, e)
	var wg sync.WaitGroup
	statuses := make(chan int, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, status, e := a.accept(ctx, sid, "event", "duplicate", []byte("{}"))
			if e != nil {
				t.Error(e)
			}
			statuses <- status
		}()
	}
	wg.Wait()
	close(statuses)
	accepted, duplicate := 0, 0
	for status := range statuses {
		switch status {
		case 200:
			duplicate++
		case 202:
			accepted++
		}
	}
	if accepted != 1 || duplicate != 11 || scalar[int](t, a.db, "SELECT count(*) FROM deliveries") != 1 {
		t.Fatal(accepted, duplicate)
	}
	if _, _, e = a.accept(ctx, sid, "event", "duplicate", []byte("{ }")); !errors.Is(e, errConflict) {
		t.Fatal("changed bytes", e)
	}
	other := newSession(t, a)
	_, status, e := a.accept(ctx, other, "event", "duplicate", []byte("{}"))
	require(t, e)
	if status != 202 {
		t.Fatal(status)
	}
}
func TestWorkersAndFencing(t *testing.T) {
	a, _ := lab(t)
	sid := newSession(t, a)
	ctx := context.Background()
	seed(t, a, sid, "duplicate")
	seed(t, a, sid, "duplicate")
	jobs := make(chan job, 2)
	for i := 0; i < 2; i++ {
		go func() {
			j, e := a.claim(ctx)
			if e != nil {
				t.Error(e)
			}
			jobs <- j
		}()
	}
	j, k := <-jobs, <-jobs
	if j.id == k.id {
		t.Fatal("shared claim")
	}
	if _, e := a.claim(ctx); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal(e)
	}
	_, e := a.db.Exec("UPDATE deliveries SET lease=now()-interval '1 second' WHERE id=$1", j.id)
	require(t, e)
	r := result{state: "delivered", outcome: "success", status: 200}
	if e = a.finish(ctx, j, r, 0); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("expired token", e)
	}
	replacement, e := a.claim(ctx)
	require(t, e)
	if replacement.id != j.id || replacement.token == j.token {
		t.Fatal("invalid recovery")
	}
	if e = a.finish(ctx, j, r, 0); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("stale token", e)
	}
	require(t, a.finish(ctx, replacement, r, 0))
	if scalar[string](t, a.db, "SELECT outcome FROM attempts WHERE delivery_id=$1 AND n=1", j.id) != "abandoned" {
		t.Fatal("lost recovery history")
	}
}
func TestExhaustionReplayAndIsolation(t *testing.T) {
	a, _ := lab(t)
	sid := newSession(t, a)
	other := newSession(t, a)
	event := seed(t, a, sid, "failure")
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		j, e := a.claim(ctx)
		require(t, e)
		r := a.deliver(ctx, j)
		if r.status != 503 {
			t.Fatal(r)
		}
		require(t, a.finish(ctx, j, r, 0))
	}
	parent := scalar[string](t, a.db, "SELECT id FROM deliveries WHERE state='exhausted'")
	_, e := a.db.Exec("UPDATE events SET mode='restored' WHERE id=$1", event)
	require(t, e)
	if _, e = a.replay(ctx, other, parent, "recover"); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("cross-session replay", e)
	}
	ids := make(chan string, 2)
	for i := 0; i < 2; i++ {
		go func() {
			id, e := a.replay(ctx, sid, parent, "recover")
			if e != nil {
				t.Error(e)
			}
			ids <- id
		}()
	}
	child := <-ids
	if child == parent || child != <-ids {
		t.Fatal("replay identity")
	}
	require(t, a.runOne(ctx, nil))
	if scalar[int](t, a.db, "SELECT count(*) FROM attempts WHERE delivery_id=$1", parent) != 3 || scalar[string](t, a.db, "SELECT delivery_id FROM labels") != child {
		t.Fatal("history or label mismatch")
	}
	b, e := a.snapshot(ctx, other)
	require(t, e)
	var snap map[string][]any
	require(t, json.Unmarshal(b, &snap))
	for k, v := range snap {
		if len(v) != 0 {
			t.Fatal(k)
		}
	}
}
func TestLostResponse(t *testing.T) {
	a, _ := lab(t)
	ctx := context.Background()
	seed(t, a, newSession(t, a), "lost")
	j, e := a.claim(ctx)
	require(t, e)
	r := a.deliver(ctx, j)
	if r.outcome != "ambiguous" {
		t.Fatal(r)
	}
	require(t, a.finish(ctx, j, r, 0))
	first := scalar[string](t, a.db, "SELECT id FROM labels")
	next, e := a.claim(ctx)
	require(t, e)
	if next.id != j.id {
		t.Fatal("delivery ID changed")
	}
	r = a.deliver(ctx, next)
	require(t, a.finish(ctx, next, r, 0))
	var label struct{ ID string }
	require(t, json.Unmarshal([]byte(r.detail), &label))
	if r.state != "delivered" || first != label.ID || scalar[int](t, a.db, "SELECT count(*) FROM labels") != 1 {
		t.Fatal(r)
	}
}
func TestAbandonedFinalAttempt(t *testing.T) {
	a, _ := lab(t)
	ctx := context.Background()
	seed(t, a, newSession(t, a), "duplicate")
	for i := 1; i <= 3; i++ {
		j, e := a.claim(ctx)
		require(t, e)
		if j.n != i {
			t.Fatal(j.n)
		}
		_, e = a.db.Exec("UPDATE deliveries SET lease=now()-interval '1 second' WHERE id=$1", j.id)
		require(t, e)
	}
	if _, e := a.claim(ctx); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal(e)
	}
	if scalar[string](t, a.db, "SELECT state FROM deliveries") != "unknown" {
		t.Fatal("expected unknown")
	}
}
func TestWorkerSubprocess(t *testing.T) {
	if os.Getenv("LAB_TEST_CHILD") != "1" {
		t.Skip("only run by the local crash harness")
	}
	db, e := sql.Open("postgres", os.Getenv("LAB_TEST_DSN"))
	require(t, e)
	defer db.Close()
	a := app{store: store{db, 1200 * time.Millisecond}, base: os.Getenv("LAB_TEST_BASE"), secret: []byte(os.Getenv("LAB_TEST_SECRET"))}
	var hook func()
	if os.Getenv("LAB_TEST_PAUSE") == "1" {
		hook = func() { fmt.Println("RECEIVER_COMMITTED"); select {} }
	}
	require(t, a.runOne(context.Background(), hook))
}
func TestWorkerCrash(t *testing.T) {
	a, dsn := lab(t)
	a.secret = []byte(token())
	seed(t, a, newSession(t, a), "duplicate")
	child := func(pause string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=^TestWorkerSubprocess$")
		cmd.Env = append(os.Environ(), "LAB_TEST_CHILD=1", "LAB_TEST_DSN="+dsn, "LAB_TEST_BASE="+a.base, "LAB_TEST_SECRET="+string(a.secret), "LAB_TEST_PAUSE="+pause)
		return cmd
	}
	first := child("1")
	stdout, e := first.StdoutPipe()
	require(t, e)
	require(t, first.Start())
	defer first.Process.Kill()
	marker := make(chan string, 1)
	go func() { line, _ := bufio.NewReader(stdout).ReadString('\n'); marker <- line }()
	select {
	case line := <-marker:
		if line != "RECEIVER_COMMITTED\n" {
			t.Fatal(line)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("worker did not reach commit barrier")
	}
	id := scalar[string](t, a.db, "SELECT id FROM deliveries WHERE state='running'")
	label := scalar[string](t, a.db, "SELECT id FROM labels WHERE delivery_id=$1", id)
	require(t, first.Process.Kill())
	if first.Wait() == nil {
		t.Fatal("worker should terminate abnormally")
	}
	remaining := scalar[float64](t, a.db, "SELECT greatest(0,extract(epoch FROM lease-clock_timestamp())) FROM deliveries WHERE id=$1", id)
	time.Sleep(time.Duration(remaining*float64(time.Second)) + 20*time.Millisecond)
	if out, e := child("0").CombinedOutput(); e != nil {
		t.Fatalf("replacement: %v %s", e, out)
	}
	history := scalar[string](t, a.db, "SELECT string_agg(outcome,',' ORDER BY n) FROM attempts WHERE delivery_id=$1", id)
	if history != "abandoned,success" || scalar[int](t, a.db, "SELECT count(*) FROM labels") != 1 || scalar[string](t, a.db, "SELECT id FROM labels") != label || scalar[string](t, a.db, "SELECT id FROM deliveries WHERE state='delivered'") != id {
		t.Fatal("recovery invariant failed")
	}
	t.Logf("delivery=%s attempts=%s label=%s labels=1", id, history, label)
}

func TestSignedIngress(t *testing.T) {
	a, _ := lab(t)
	c := &http.Cookie{Name: "lab", Value: token()}
	_, e := a.db.Exec("INSERT INTO sessions(id) VALUES($1)", sidFrom(c.Value))
	require(t, e)
	b := []byte(`{"id":"sample","type":"order.created","order":"ORD-1"}`)
	for _, valid := range []bool{false, true} {
		req, e := http.NewRequest("POST", a.base+"/api/ingest", bytes.NewReader(b))
		require(t, e)
		req.AddCookie(c)
		if valid {
			req.Header.Set("X-Store-Signature", sign(a.secret, b))
		}
		res, e := http.DefaultClient.Do(req)
		require(t, e)
		res.Body.Close()
		if (!valid && res.StatusCode != 401) || (valid && res.StatusCode != 202) {
			t.Fatal(res.StatusCode)
		}
	}
}
