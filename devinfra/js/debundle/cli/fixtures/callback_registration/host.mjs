export const host = { saved: [] };

export function save(_name, callback) {
  host.saved.push(callback);
}

export function register(callback) {
  host.retained = callback;
  const mode = globalThis.registrationMode;
  if (mode === "now") host.immediate = callback();
  if (mode === "catch") {
    try {
      host.immediate = callback();
    } catch (error) {
      host.immediate = error.name;
    }
  }
  if (mode === "write") host.immediate = callback(7);
  if (mode === "throw") throw new Error("registration failed");
}
