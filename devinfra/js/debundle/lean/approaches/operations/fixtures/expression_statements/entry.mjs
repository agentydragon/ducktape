/* global record, observer */
const seed = 7;
record(seed);
observer.value = seed + 1;
({ value: observer.copied } = observer);
export const answer = seed;
