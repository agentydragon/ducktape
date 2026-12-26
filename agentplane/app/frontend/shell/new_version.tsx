/**
 * Offers a reload once the server holds a newer build than this tab runs. index.html, main.js and
 * main.css keep their names across rollouts and are revalidated on each load, so a reload is all a
 * tab needs. The check runs when the tab returns to the foreground, when a lazy chunk fails to load
 * (a rollout removes old chunk names) and when a stream's frame handler throws (a newer server may
 * send frames this build cannot read), never on a timer.
 */
import { Button, Text } from "@mantine/core";
import { type JSX, useEffect, useState } from "react";

import { CHUNK_LOAD_FAILED } from "../../../../util/frontend/chunk_load";
import { STREAM_FRAME_REJECTED } from "../transport/stream_reader";

// serving/static_site.py stamps this tag into the served index.html from every other served file.
const BUILD_META = 'meta[name="agentplane-build"]';

function buildOf(page: Document): string | null {
  return page.querySelector<HTMLMetaElement>(BUILD_META)?.content ?? null;
}

/** Whether a reload would load a build other than `running`. A page without a stamp, such as a
 * sign-in page, names no build and so no newer one. */
export async function newerBuildServed(running: string): Promise<boolean> {
  // The page a reload loads (routes live in the hash): usually a 304 for the copy this tab loaded.
  const response = await fetch("/", { cache: "no-cache" });
  if (!response.ok) throw new Error(`the app page answered ${response.status}`);
  const served = buildOf(new DOMParser().parseFromString(await response.text(), "text/html"));
  return served !== null && served !== running;
}

export function NewVersionNotice(): JSX.Element | null {
  const [available, setAvailable] = useState(false);

  useEffect(() => {
    const running = buildOf(document);
    // Development and test servers serve an unstamped page: there is no build to compare.
    if (available || running === null) return;
    let checking = false;
    const check = (): void => {
      if (checking) return;
      checking = true;
      void newerBuildServed(running)
        .then((newer) => {
          if (newer) setAvailable(true);
        })
        .catch((error: unknown) => console.warn("Could not check for a new Agentplane version", error))
        .finally(() => {
          checking = false;
        });
    };
    const onVisibilityChange = (): void => {
      if (document.visibilityState === "visible") check();
    };
    document.addEventListener("visibilitychange", onVisibilityChange);
    window.addEventListener(CHUNK_LOAD_FAILED, check);
    window.addEventListener(STREAM_FRAME_REJECTED, check);
    return () => {
      document.removeEventListener("visibilitychange", onVisibilityChange);
      window.removeEventListener(CHUNK_LOAD_FAILED, check);
      window.removeEventListener(STREAM_FRAME_REJECTED, check);
    };
  }, [available]);

  if (!available) return null;
  return (
    <section className="agentplane-new-version" aria-label="New version">
      <Text size="sm">A new version of Agentplane is available.</Text>
      <Button size="compact-sm" variant="light" onClick={() => window.location.reload()}>
        Reload
      </Button>
    </section>
  );
}
