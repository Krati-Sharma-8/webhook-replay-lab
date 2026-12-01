import { useState } from "react";
import { createRoot } from "react-dom/client";
import { Icon } from "./Icons";
import type { Attempt, Delivery, StoreEvent, Snapshot } from "./types";
import { useConsole } from "./useConsole";
import "./style.css";

const fmt = new Intl.DateTimeFormat("en-GB", {
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  timeZone: "UTC",
});
const time = (value?: string | null) =>
  value ? fmt.format(new Date(value)) : "—";
const short = (id: string) =>
  String(id).length > 14 ? String(id).slice(0, 8) : String(id);
const stateName: Record<Delivery["state"], string> = {
  queued: "Queued",
  running: "In flight",
  retry: "Retry scheduled",
  exhausted: "Attempts exhausted",
  unknown: "Outcome unknown",
  permanent: "Rejected",
  delivered: "Delivered",
};
const scene = {
  failure: "Shipping outage",
  restored: "Shipping outage",
  duplicate: "Duplicate event",
  lost: "Lost response",
};
function orderName(event: StoreEvent) {
  const order = event.body.order;
  return typeof order === "string"
    ? order
    : String(order?.id || event.external_id);
}
function describe(event?: StoreEvent, delivery?: Delivery) {
  if (!event)
    return [
      "Investigate a missing order",
      "Send a signed test order, watch shipping fail, then recover the delivery.",
    ];
  if (delivery?.state === "delivered")
    return [
      "Shipping label recorded",
      event.mode === "lost"
        ? "The receiver returned its existing label when the worker retried."
        : "The shipping app processed the order. Inspect the label and its delivery history below.",
    ];
  if (delivery?.state === "exhausted")
    return event.mode === "restored"
      ? [
          "Shipping is back online",
          "Replay this event to create a linked delivery and send the original order again.",
        ]
      : [
          "Shipping attempts exhausted",
          "The shipping simulator rejected the deliveries. Restore it to make recovery available.",
        ];
  if (delivery?.state === "unknown")
    return [
      "Delivery outcome unknown",
      "The worker could not confirm receipt. Inspect the attempts and receiver records before taking further action.",
    ];
  if (delivery?.state === "permanent")
    return [
      "Shipping rejected the order",
      "The receiver returned a permanent error. Inspect the response below.",
    ];
  if (event.mode === "duplicate")
    return [
      "Checking duplicate ingestion",
      "The store submits identical signed bytes twice. Inspect both acknowledgements below.",
    ];
  if (event.mode === "lost")
    return [
      "Waiting for confirmation",
      "Shipping commits a label and delays its first response beyond the worker timeout.",
    ];
  return [
    "Order queued for shipping",
    "Follow the worker’s attempts while the shipping simulator returns HTTP 503.",
  ];
}
function outcome(attempt: Attempt) {
  if (!attempt.finished) return "In flight";
  if (attempt.status) return `HTTP ${attempt.status}`;
  return attempt.outcome.replaceAll("_", " ");
}
function Timeline({
  deliveries,
  attempts,
  selected,
  onSelect,
}: {
  deliveries: Delivery[];
  attempts: Attempt[];
  selected?: Attempt;
  onSelect: (a: Attempt) => void;
}) {
  return (
    <section className="panel timeline">
      <div className="panelhead">
        <h2>
          <Icon name="pulse" />
          Delivery timeline
        </h2>
        <span className="meta">UTC</span>
      </div>
      {!deliveries.length && (
        <div className="empty">
          <Icon name="clock" size={28} />
          <strong>Awaiting the first delivery</strong>
          <span>Each worker attempt will appear here.</span>
        </div>
      )}
      {deliveries.map((d) => (
        <article className="delivery" key={d.id}>
          <div className="deliveryhead">
            <div>
              <strong>{d.parent ? "Manual replay" : "Initial delivery"}</strong>
              <span className="idline" title={String(d.id)}>
                #{short(d.id)}
                {d.parent ? " · replay of #" + short(d.parent) : ""}
              </span>
            </div>
            <span className={"status " + d.state}>{stateName[d.state]}</span>
          </div>
          {attempts
            .filter((a) => a.delivery_id === d.id)
            .map((a) => (
              <button
                className={"attempt " + (a === selected ? "selected" : "")}
                key={a.n}
                onClick={() => onSelect(a)}
                aria-pressed={a === selected}
              >
                <span
                  className={
                    "marker " + (a.status && a.status < 300 ? "ok" : "")
                  }
                />
                <div>
                  <strong>Automatic attempt {a.n}</strong>
                  <small>
                    {a.next_retry
                      ? "Next retry " + time(a.next_retry)
                      : a.finished
                        ? a.outcome.replaceAll("_", " ")
                        : "Awaiting receiver"}
                  </small>
                </div>
                <span className="attemptend">
                  <b>{outcome(a)}</b>
                  <small>{time(a.started)}</small>
                </span>
              </button>
            ))}
        </article>
      ))}
    </section>
  );
}
function Inspector({
  event,
  attempt,
}: {
  event?: StoreEvent;
  attempt?: Attempt;
}) {
  const [tab, setTab] = useState<"request" | "response">("request");
  return (
    <section className="panel inspector">
      <div className="panelhead">
        <h2>
          <Icon name="code" />
          Inspector
        </h2>
      </div>
      <div className="tabs" role="group" aria-label="Inspector view">
        {(["request", "response"] as const).map((t) => (
          <button key={t} onClick={() => setTab(t)} aria-pressed={tab === t}>
            {t === "request" ? "Request" : "Response"}
          </button>
        ))}
      </div>
      {event ? (
        tab === "request" ? (
          <>
            <div className="wire">
              <b>POST</b> shipping simulator
            </div>
            <pre>{JSON.stringify(event.body, null, 2)}</pre>
            {attempt && (
              <small className="wrap mono">
                Delivery ID · {attempt.delivery_id}
              </small>
            )}
          </>
        ) : attempt ? (
          <>
            <div className="wire">
              {outcome(attempt)} · Attempt {attempt.n}
            </div>
            <pre>
              {attempt.detail ||
                (attempt.finished
                  ? "No response body recorded."
                  : "Awaiting response.")}
            </pre>
            <small className="mono">
              Started {time(attempt.started)} UTC
              <br />
              Finished {time(attempt.finished)} UTC
            </small>
          </>
        ) : (
          <p className="dim">Waiting for a delivery attempt.</p>
        )
      ) : (
        <p className="dim">
          Start a scenario to inspect the payload and response.
        </p>
      )}
    </section>
  );
}
function Records({
  data,
  event,
  deliveries,
}: {
  data: Snapshot;
  event: StoreEvent;
  deliveries: Delivery[];
}) {
  const labels = data.labels.filter((l) =>
    deliveries.some((d) => d.id === l.delivery_id),
  );
  const acks = data.acks.filter((a) => a.event_id === event.id);
  return (
    <section className="panel records">
      <div className="panelhead">
        <h2>
          <Icon name="tag" />
          Receiver records
        </h2>
        <span className="meta">
          {labels.length} {labels.length === 1 ? "label" : "labels"}
        </span>
      </div>
      {labels.map((l) => (
        <div className="labelrow" key={l.id}>
          <Icon name="check" />
          <div>
            <strong>Shipping label</strong>
            <code data-testid="label-id">{l.id}</code>
          </div>
          <time title={l.created}>
            {new Date(l.created)
              .toISOString()
              .replace("T", " ")
              .replace(/\.\d+Z$/, " UTC")}
          </time>
        </div>
      ))}
      {!labels.length && (
        <p className="dim">No shipping labels recorded for this order.</p>
      )}
      {event.mode === "duplicate" && (
        <div className="acks">
          <h3>Ingestion acknowledgements</h3>
          <p>
            {data.events.filter((e) => e.id === event.id).length} accepted event
            · {deliveries.filter((d) => !d.parent).length} initial delivery
          </p>
          {acks.map((a, i) => (
            <div key={i}>
              Submission {i + 1}
              <b>{a.status}</b>
              <time>{time(a.created)} UTC</time>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}

function App() {
  const { data, connection, error, busy, act, reconnect } = useConsole();
  const [picked, setPicked] = useState<string | null>(null);
  const [attemptKey, setAttemptKey] = useState("");
  const event =
    data?.events.find((e) => e.id === picked) ?? data?.events.at(-1);
  const deliveries =
    data?.deliveries.filter((d) => d.event_id === event?.id) ?? [];
  const latest = deliveries.at(-1);
  const attempts =
    data?.attempts.filter((a) =>
      deliveries.some((d) => d.id === a.delivery_id),
    ) ?? [];
  const getKey = (a: Attempt) => a.delivery_id + "/" + a.n;
  const selected =
    attempts.find((a) => getKey(a) === attemptKey) ?? attempts.at(-1);
  const [title, description] = describe(event, latest);
  const locked = busy || !data || connection !== "Live";
  const run = async (scenario: string) => {
    if (await act("/api/demo/" + scenario)) {
      setPicked(null);
      setAttemptKey("");
    }
  };
  const exhausted = latest?.state === "exhausted";
  const restore = exhausted && event?.mode === "failure";
  const replay = exhausted && event?.mode === "restored";
  return (
    <>
      <header className="top">
        <div className="shell topline">
          <div className="brand">
            <span className="brandmark">
              <Icon name="route" size={24} />
            </span>
            Webhook Replay Lab
          </div>
          <span
            className={"connection " + (connection === "Live" ? "online" : "")}
          >
            <i />
            {connection === "Live" ? "Live connection" : connection}
          </span>
        </div>
      </header>
      <main className="shell">
        <div className="pagetitle">
          <div>
            <p className="eyebrow">Developer workspace</p>
            <h1>Delivery console</h1>
            <p>Trace an order from the store to the shipping app.</p>
          </div>
          <div className="owner">
            Portfolio project<strong>Krati Sharma</strong>
          </div>
        </div>
        {error && (
          <div role="alert" className="alert">
            <Icon name="warning" />
            <span>{error}</span>
            <button onClick={reconnect}>Reconnect</button>
          </div>
        )}
        {connection === "Reconnecting" && (
          <p className="notice" role="status">
            Connection interrupted. Showing the last saved view while
            reconnecting.
          </p>
        )}
        <section className="hero">
          <div className="heroBody">
            <div className="herolabel">
              <span className="dot" />
              {event ? scene[event.mode] : "Guided failure demo"}
            </div>
            <h2>{title}</h2>
            <p>{description}</p>
            <div className="actions">
              {restore ? (
                <button
                  disabled={locked}
                  onClick={() => void act("/api/restore/" + event.id)}
                >
                  <Icon name="refresh" />
                  Restore shipping app
                </button>
              ) : replay && latest ? (
                <button
                  disabled={locked}
                  onClick={() =>
                    void act("/api/replay/" + latest.id, "replay-" + latest.id)
                  }
                >
                  <Icon name="refresh" />
                  Replay event
                </button>
              ) : (
                <button disabled={locked} onClick={() => void run("failure")}>
                  <Icon name="play" size={15} />
                  Run failure demo
                </button>
              )}
              {event && <span className="heroOrder">{orderName(event)}</span>}
            </div>
          </div>
          <div className="routecard">
            <span className="eyebrow">Delivery route</span>
            <div>
              <span className="routemark">
                <Icon name="store" />
              </span>
              <p>
                <strong>Online store</strong>
                <small>Source simulator</small>
              </p>
            </div>
            <div>
              <span className="routemark">
                <Icon name="truck" />
              </span>
              <p>
                <strong>Shipping app</strong>
                <small>Destination simulator</small>
              </p>
            </div>
          </div>
        </section>
        <div className="scenario">
          <span>Failure controls</span>
          <button disabled={locked} onClick={() => void run("duplicate")}>
            <Icon name="duplicate" size={16} />
            Send duplicate
          </button>
          <button disabled={locked} onClick={() => void run("lost")}>
            <Icon name="unplug" size={16} />
            Lose the response
          </button>
        </div>
        <div className="workgrid">
          <section className="panel feed">
            <div className="panelhead">
              <h2>
                <Icon name="feed" />
                Event feed
              </h2>
              {data && <span className="counter">{data.events.length}</span>}
            </div>
            {!data ? (
              <p className="dim">Loading session records…</p>
            ) : !data.events.length ? (
              <div className="empty">
                <Icon name="box" size={27} />
                <strong>No orders yet</strong>
                <span>Run a demo to receive an event.</span>
              </div>
            ) : (
              <div className="eventlist">
                {[...data.events].reverse().map((e) => (
                  <button
                    key={e.id}
                    aria-pressed={e.id === event?.id}
                    onClick={() => {
                      setPicked(e.id);
                      setAttemptKey("");
                    }}
                  >
                    <span className="eventtop">
                      <strong>{orderName(e)}</strong>
                      <small>{time(e.created)}</small>
                    </span>
                    <code>{e.body.type}</code>
                    <small>{scene[e.mode]}</small>
                  </button>
                ))}
              </div>
            )}
          </section>
          <Timeline
            deliveries={deliveries}
            attempts={attempts}
            selected={selected}
            onSelect={(a) => setAttemptKey(getKey(a))}
          />
          <Inspector event={event} attempt={selected} />
        </div>
        {data && event && (
          <Records data={data} event={event} deliveries={deliveries} />
        )}
        <footer>
          <span>
            <Icon name="stack" size={15} />
            PostgreSQL-backed session
          </span>
          <span>All times UTC</span>
        </footer>
      </main>
    </>
  );
}
createRoot(document.getElementById("root")!).render(<App />);
