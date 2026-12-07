let contextValue;

export function configure() {
  console.log("configure");
  contextValue = "configured";
}

export function createContext() {
  if (contextValue === undefined) {
    throw new RangeError("context factory ran before configuration");
  }
  console.log("context");
  return { value: contextValue };
}

export function createIcon(context) {
  console.log("icon");
  return { context };
}
