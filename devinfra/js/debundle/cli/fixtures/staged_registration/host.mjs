export const host = { fail: false };

export function register(callback) {
  host.retained = callback;
  const reply = callback(true);
  if (host.fail) throw new Error("failed");
  return reply;
}
