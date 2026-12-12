export const host = { mode: "later", saved: [] };

export function save(callback) {
  host.saved.push(callback);
}

export function register(callback) {
  host.retained = callback;
  if (host.mode === "now") host.immediate = callback();
  if (host.mode === "catch") {
    try {
      host.immediate = callback();
    } catch (error) {
      host.immediate = error.name;
    }
  }
  if (host.mode === "write") host.immediate = callback(7);
  if (host.mode === "throw") throw new Error("registration failed");
}
