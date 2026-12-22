export const host = { propagate: false, events: [] };

export function begin() {
  host.events.push("begin");
}

export function register(callback) {
  host.events.push("register");
  host.retained = callback;
  try {
    callback(true);
  } catch (error) {
    host.events.push(error);
    if (host.propagate) throw error;
    return true;
  }
  return false;
}

export function confirm(callback) {
  if (callback !== host.retained) throw "changed handle";
  host.events.push("confirm");
}
