/**
 * Window event fired when a lazily loaded chunk fails to load. A rollout removes the old build's
 * chunk names from the server, so an app may take the event as a cue to check for a newer build.
 */
export const CHUNK_LOAD_FAILED = "chunk-load-failed";

/** Runs `load`, a dynamic `import()`, and fires `CHUNK_LOAD_FAILED` before rethrowing its failure. */
export async function importChunk<T>(load: () => Promise<T>): Promise<T> {
  try {
    return await load();
  } catch (error) {
    window.dispatchEvent(new Event(CHUNK_LOAD_FAILED));
    throw error;
  }
}
