import { useEffect, useState } from "react";
import type { Snapshot } from "./types";

async function request(path: string, options: RequestInit = {}) {
  const response = await fetch(path, { cache: "no-store", ...options });
  if (!response.ok) {
    const detail = (await response.text()).slice(0, 360);
    throw new Error(`HTTP ${response.status}${detail ? " · " + detail : ""}`);
  }
  return response;
}

export function useConsole() {
  const [data, setData] = useState<Snapshot>();
  const [connection, setConnection] = useState("Connecting");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [run, setRun] = useState(0);
  useEffect(() => {
    let active = true;
    let stream: EventSource | undefined;
    const abort = new AbortController();
    async function connect() {
      try {
        setConnection("Connecting");
        await request("/api/session", { method: "POST", signal: abort.signal });
        const initial = await request("/api/state", { signal: abort.signal });
        const snapshot: Snapshot = await initial.json();
        if (!active) return;
        setData(snapshot);
        stream = new EventSource("/api/live");
        stream.onopen = () => setConnection("Live");
        stream.onerror = () => setConnection("Reconnecting");
        // Every stream sends its own initial database snapshot, closing the GET/subscribe gap.
        stream.onmessage = (event) => {
          try {
            setData(JSON.parse(event.data));
            setConnection("Live");
          } catch {
            setError(
              "The live update could not be read. Reconnect to refresh the records.",
            );
          }
        };
      } catch (reason) {
        if (active) {
          setError(String(reason));
          setConnection("Offline");
        }
      }
    }
    void connect();
    return () => {
      active = false;
      abort.abort();
      stream?.close();
    };
  }, [run]);

  async function act(path: string, key?: string) {
    if (busy) return false;
    setBusy(true);
    setError("");
    try {
      await request(path, {
        method: "POST",
        headers: key ? { "Idempotency-Key": key } : {},
      });
      return true;
    } catch (reason) {
      setError(String(reason));
      return false;
    } finally {
      setBusy(false);
    }
  }
  return {
    data,
    connection,
    error,
    busy,
    act,
    reconnect() {
      setError("");
      setRun((n) => n + 1);
    },
  };
}
