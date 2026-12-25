import { useEffect, useState } from "react";

const TICK_MS = 1_000;

/** A local presentation clock; it never fetches or changes the displayed server view. */
export function useLiveNow(): number {
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    const tick = globalThis.setInterval(() => setNow(Date.now()), TICK_MS);
    return () => globalThis.clearInterval(tick);
  }, []);

  return now;
}
