function handler() {
  return 7;
}
const registry = { handler: handler };
const registered = registry[handler.name] === handler;
export { handler as run, registered };
