/** Typed switches of one mock service. A fixture sets them before mounting, or later followed by `publishStreams`. */
export class SceneFlags<T extends string> extends Set<T> {
  readonly set = (flag: T, on = true): void => {
    if (on) this.add(flag);
    else this.delete(flag);
  };

  // Watches flagged to drop whose first opening is already sent, by method and resource.
  readonly #opened = new Set<string>();

  /** Whether `flag` drops this watch and it has sent its opening once: its reconnects fail, so the outage lasts. */
  droppedBefore(flag: T, method: { name: string }, resource = ""): boolean {
    if (!this.has(flag)) return false;
    const key = `${method.name} ${resource}`;
    if (this.#opened.has(key)) return true;
    this.#opened.add(key);
    return false;
  }
}
