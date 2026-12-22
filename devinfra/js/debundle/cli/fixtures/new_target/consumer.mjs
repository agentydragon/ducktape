import { Box, Crate, Failure, Made, Timeout, made, startup } from "./entry.mjs";
console.log(...startup);
const failure = new Failure("lost");
const timeout = new Timeout("late");
console.log(failure instanceof Failure, failure.name, failure.message, timeout instanceof Timeout, timeout.name);
// A subclass constructed through Reflect forwards its own newTarget.
const reflected = Reflect.construct(Failure, ["swapped"], Timeout);
console.log(reflected instanceof Timeout, reflected.name, new Made("direct").kind, made.kind);
console.log(new Crate().made === Crate, new Box().made === Box);
