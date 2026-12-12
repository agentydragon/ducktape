export let live = false;
export const failure = {};

export function first() {
  live = true;
  return "written";
}

export function second(raise) {
  live = false;
  if (raise) throw failure;
  return "written";
}
