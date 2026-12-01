# Webhook Replay Lab

A developer console for finding out why an order never reached shipping, recovering it, and inspecting the shipping label that was actually recorded.

[Open the live demo](https://webhook-replay-lab.onrender.com) · Built for Krati Sharma’s backend engineering portfolio. The free web service sleeps after inactivity. Allow about a minute for the first visit to wake it.

![The actual console after an order recovered: three failed attempts, a linked manual replay, and a shipping label](docs/console.png)

## Try the delivery flow

1. Click **Run failure demo**. The simulated store sends a signed `order.created` request. The worker calls the simulated shipping app over HTTP. It returns 503 three times. Expand an attempt to inspect the exchange.
2. Click **Restore shipping app**, then **Replay event**. A new delivery succeeds. Compare its ID with the exhausted original, which retains all three attempts.
3. Reload. The session cookie resumes the order, both deliveries, and the label with its creation time.
4. **Send duplicate** submits identical bytes twice. Inspect the 202 and 200 acknowledgements and the single initial delivery.
5. **Lose the response** lets shipping commit first, then delays the response past the 1.1-second deadline. The automatic retry uses the same delivery ID and receives the stored label.

The store and shipping app are fictional. HTTP calls, worker processes, leases, PostgreSQL transactions and labels are real.

## Run locally

Requires Docker with Compose v2, Make and OpenSSL. From the repository root:

```sh
make up
curl --fail http://localhost:8080/readyz
make crash-demo
```

The first command generates local secrets in an ignored, mode-0600 `.env`, builds React and Go, starts PostgreSQL, runs the migration, and starts the web and worker containers. Open http://localhost:8080. If startup is still in progress, use `docker compose ps`. Stop with `docker compose down`. The named volume retains records.

## Architecture

```mermaid
flowchart TD
    U["React console"] -->|scenario control| S["Store simulator"]
    S -->|signed HTTP| A["Go ingestion API"]
    A -->|event and initial job| P[(PostgreSQL)]
    W["Go worker"] -->|claim and finalize| P
    W -->|HTTP with delivery ID| R["Shipping simulator"]
    R -->|unique label| P
    P -->|session snapshot| L["Go SSE handler"]
    L --> U
```

One Go binary runs as `web`, `worker`, or `migrate`. Both simulators are routes in the web process. Each worker handles one delivery at a time. Additional workers can claim different rows.

## Engineering walkthrough

- [Accept the event and enqueue its initial delivery](store.go#L35). HMAC-SHA256 covers the exact raw request bytes. The unique identity is (session, source, external event ID). A repeated ID with byte-for-byte identical content gets 200 and an acknowledgement record. Changed bytes, including whitespace differences, get 409. The first accept, its acknowledgement and its initial job commit together before 202. A session-row lock serializes the per-session budgets. The unique indexes enforce identity independently.
- [Claim a due job](sql/claim.sql) and [finalize under its lease](store.go#L126). A short transaction locks one eligible row with `FOR UPDATE SKIP LOCKED`, assigns a fresh token and starts an attempt. The HTTP call happens after commit. Finalization locks the row, checks the token and database-clock expiry, then updates the job and attempt together. An expired claim becomes an abandoned attempt when another worker claims it. A final abandoned attempt ends in **Outcome unknown**.
- [Kill the worker after a receiver commit](integration_test.go#L287). The test launches a real subprocess with a test-only post-response barrier, checks the committed label while the job is still running, kills the child, waits for the database lease deadline, and starts a replacement process. Assertions compare delivery identity, both attempt outcomes, label identity and count. The production binary exposes no termination control.

### What retry and replay guarantee

Automatic delivery has **at-least-once attempt semantics with a finite retry budget**. An HTTP timeout can happen after a business action has committed. Shipping uses a unique (session, delivery ID) row as both its deduplication record and its label. Concurrent inserts resolve to one committed label. A repeated delivery reads that row and returns the original ID and timestamp. This guarantee requires the receiver to commit its business action and deduplication together.

A manual replay has a new ID linked to its parent. Repeating its operation key returns the same child. The guided API allows one replay of an exhausted initial delivery after restoration. A new ID after an ambiguous result could create a second business action. The console therefore exposes replay only after known failure.

| Outcome | Worker behavior |
| --- | --- |
| 2xx with a label ID | Record success and the bounded response |
| 408, 429, 5xx, including the demo’s 503 | Retry |
| Transport timeout, incomplete or oversized response, malformed 2xx | Record ambiguous outcome and retry |
| Other status, such as 400 or 403 | Record permanent rejection |
| Worker dies with the lease | Mark the prior attempt abandoned during recovery; it consumes one attempt |

The demo allows three attempts. After retryable results, delays are 1 s and 2 s plus 0–250 ms jitter. An expired worker lease (4 s in production, 1.2 s in the crash test) is eligible for recovery immediately. If retries exhaust with ambiguity in the recorded history, the final state is unknown. For the built-in 503, the simulator rejects before committing a label. Arbitrary receivers can have different 5xx semantics.

### State and operating limits

- SSE sends an initial, transaction-consistent snapshot from one PostgreSQL query. Every 500 ms it compares a new snapshot with the previous one. On reconnect the client gets a fresh complete snapshot, including attempts committed while disconnected. The stream rotates after 30 seconds. Fast intermediate states may coalesce; the stored attempt history remains available.
- The queue shares the database transaction with ingestion, avoiding a separate broker and a database-to-broker handoff. Polling, row churn and snapshot reads consume database capacity. This small bounded console has no throughput benchmark, long-running lease renewal, cross-region failover or external destinations.
- One store, one event type, one fixed server-configured destination. Public callers cannot choose outbound URLs or headers. HTTP redirects are disabled. Cookies are random, HttpOnly and SameSite=Strict. PostgreSQL holds the cookie digest. Production uses Secure cookies. The receiver checks its own domain-separated HMAC.
- A session lasts 24 hours. The web process sweeps expired sessions and their dependent rows every minute. Limits per session are 24 events and 64 acknowledgements. Admission allows up to 60 new sessions per minute and 1,000 retained sessions globally. The web instance allows 96 concurrent handlers and 32 SSE streams. Each request body is capped at 4 KiB and recorded outbound response detail at 1 KiB. Global admission limits can cause a busy public demo to refuse new visitors.
- Request logs contain route patterns, request IDs and elapsed time. `/healthz` checks web liveness; `/readyz` checks database/schema availability. Worker shutdown cancels its current request; an unfinished lease can be recovered. The demo has no external worker heartbeat monitor.

## Send a signed request

```sh
set -a
. ./.env
set +a
./scripts/sample-sender.sh
```

The [sample sender](scripts/sample-sender.sh) obtains a session cookie, computes the signature and sends the request unchanged. Its exact body is:

```json
{"id":"store-event-101","type":"order.created","order":"ORD-101"}
```

Use `POST /api/ingest`, `Content-Type: application/json`, the session cookie, and `X-Store-Signature: sha256=<lowercase hex HMAC-SHA256>`. The signing key is the UTF-8 bytes of `SIGNING_SECRET`. The example signs no trailing newline. The public browser calls the server-side store simulator, which holds the secret.

## Verify worker recovery

```sh
make crash-demo
```

By default this runs in a disposable Compose project containing a separate PostgreSQL instance and a Go test container. It cleans up that project's volumes afterward. With Go installed and `TEST_DATABASE_URL` pointing to a PostgreSQL test database, the same command creates and removes a unique schema there. Expected output includes the following, with generated UUIDs:

```text
delivery=<original delivery UUID> attempts=abandoned,success label=<original label UUID> labels=1
--- PASS: TestWorkerCrash
```

Run all Go integration checks with `make test`. The [CI workflow](.github/workflows/verify.yml) also checks formatting, runs `go vet`, the race detector, TypeScript, a production build, a real Chromium recovery test and a deployment image build.

In one local Chromium run against the Go worker and PostgreSQL 17.12, first navigation to recovered label took **6.004 s** with automated clicks. Reload preserved the label and original attempts. This measures the application path on a local machine. Human reading time and hosted latency have not been measured. Local checks also observed one label after the response-loss retry and an empty event feed in an independent browser session.

## Deploy on an existing Docker host

Use a host with persistent disk, public DNS, and inbound TCP 80/443. The included [HTTPS overlay](compose.https.yaml) runs Caddy, obtains a TLS certificate and enables Secure cookies. Keep database and worker ports private. Point a hostname you control at the host, clone this repository, then run:

```sh
make init
export DOMAIN=your-existing-demo-host.example.org
docker compose -f compose.yaml -f compose.https.yaml up -d --build
curl --fail "https://$DOMAIN/readyz"
docker compose ps
```

The web and worker must share the same database and signing secret. In a split-service deployment, set `INTERNAL_BASE_URL` to the web service's private address and set `COOKIE_SECURE=true` on the web service. Run `lab migrate` before serving traffic. Persist PostgreSQL's data directory and Caddy's certificate volume across deployments. Database backup, host monitoring, and DNS are operator responsibilities.
