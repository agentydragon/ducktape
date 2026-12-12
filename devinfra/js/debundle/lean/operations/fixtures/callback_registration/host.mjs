export const host = { mode: "later" };

export function register(callback) {
  host.retained = callback;
  if (host.mode === "now") host.immediate = callback();
  if (host.mode === "throw") throw new Error("registration failed");
}
