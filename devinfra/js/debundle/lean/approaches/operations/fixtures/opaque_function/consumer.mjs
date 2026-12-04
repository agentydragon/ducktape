import { calls, describe, scaled, steps, total } from "./entry.mjs";

console.log(total({ x: 2, y: 5 }), [...steps(3)].join(","), describe({ name: "late", size: 7 }), calls);
console.log(Object.getPrototypeOf(scaled).constructor.name, Object.getPrototypeOf(steps).constructor.name);
console.log(await scaled(4), [scaled.name, scaled.length, steps.name, describe.length].join(","));
