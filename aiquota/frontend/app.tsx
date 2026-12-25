import { useEffect, useState, type JSX } from "react";

import { useEventStream, type EventStreamState } from "../../dashboard/frontend/event_stream";
import type { AllQuotasView } from "./schema";
import { Dashboard } from "./dashboard";

const TICK_MS = 1_000;

export function App({
  embedded = false,
  stream,
}: {
  embedded?: boolean;
  stream?: EventStreamState<AllQuotasView>;
}): JSX.Element {
  const ownStream = useEventStream<AllQuotasView>("/api/quota/v1/events", stream === undefined);
  const activeStream = stream ?? ownStream;
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    const tick = globalThis.setInterval(() => setNow(Date.now()), TICK_MS);
    return () => globalThis.clearInterval(tick);
  }, []);

  const connecting = activeStream.connection === "connecting";
  const stopped = activeStream.connection === "offline" || activeStream.connection === "reconnecting";
  return (
    <Dashboard
      quotas={activeStream.view}
      now={now}
      error={activeStream.error}
      connecting={connecting}
      stopped={stopped}
      embedded={embedded}
      health={activeStream.health}
      connection={activeStream.connection}
    />
  );
}
