import { Branching, EarlyThis, Guarded, Selecting, log } from "./entry.mjs";
const attempt = (make) => {
  try {
    console.log(JSON.stringify(make()));
  } catch (error) {
    console.log(error.name);
  }
};
attempt(() => new Guarded({ strict: true, name: "named" }));
attempt(() => new Guarded({ strict: true }));
attempt(() => new Guarded({ id: 7 }));
attempt(() => new Branching(true));
attempt(() => new Branching(false));
attempt(() => new EarlyThis(false));
// `this` is unbound until the superclass call returns.
attempt(() => new EarlyThis(true));
attempt(() => new Selecting("direct"));
attempt(() => new Selecting({ value: 1, late: true, kept: 2 }));
attempt(() => new Selecting({ value: 3, kept: 4 }));
console.log(log.join(","));
