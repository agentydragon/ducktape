import { Base, Counter, Derived, First, Gauge, Second, log } from "./entry.mjs";
function attempt(run) {
  try {
    return run();
  } catch (error) {
    return error.constructor.name;
  }
}
console.log(log.join(","));
const counter = new Counter().increment().increment();
new Counter();
console.log(counter.count, Counter.instances, Counter.owns(counter), Counter.owns({}));
console.log(
  attempt(() => Counter.read({})),
  attempt(() => Counter.owns(1))
);
const derived = new Derived("d");
console.log(derived.describe(), Derived.owns(derived), Derived.owns(new Base("b")), derived instanceof Base);
console.log(First.owns(new First()), First.owns(new Second()), Second.owns(new Second()));
const gauge = new Gauge(212);
console.log(
  gauge.read(),
  Gauge.count(),
  Gauge.owns(gauge),
  Gauge.owns({}),
  attempt(() => gauge.relabel())
);
