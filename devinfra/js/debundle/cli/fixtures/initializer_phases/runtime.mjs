// Each phase records itself so that certified startup can observe the order.
export const phases = [];
let contextValue;

export function configure() {
  phases.push("configure");
  contextValue = "configured";
}

export function createContext() {
  if (contextValue === undefined) {
    throw new RangeError("context factory ran before configuration");
  }
  phases.push("context");
  return { value: contextValue };
}

export function createIcon(context) {
  phases.push("icon");
  return { context };
}
