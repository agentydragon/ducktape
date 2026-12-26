import assert from "node:assert/strict";
import { checkCompletion, checkSliceStop } from "./differential_oracle.mjs";

const node = { end: "normal", out: ["before", "after"], detail: "" };
const job = { label: "named", node, result: { ...node, pendingJobs: 0 } };
checkCompletion(job);
const stop = { detail: "unsupported host reference JSON.stringify", region: 2, left: 0, out: ["before"] };
const stopped = { ...job, expectEnd: "unknown", result: { ...stop, end: "unknown" }, expectedStop: stop };
checkCompletion(stopped);

for (const result of [
  stopped.result,
  { ...stopped.result, out: [] },
  { ...job.result, end: "throw" },
  { ...job.result, out: ["before"] },
]) {
  assert.throws(() => checkCompletion({ ...job, result }), /named/);
}
for (const mutation of [{ region: 1 }, { left: 1 }, { detail: "other" }, { out: [] }, { out: ["wrong"] }, node]) {
  assert.throws(() => checkCompletion({ ...stopped, result: { ...stopped.result, ...mutation } }), /named/);
}
assert.throws(() => checkCompletion({ ...stopped, expectedStop: undefined }), /missing boundary/);

assert.throws(() => checkCompletion({ ...job, result: { ...node, pendingJobs: 1 } }), /unfinished job drain/);
const duringDrain = { ...stop, region: 0, pendingJobs: 1 };
const queued = { ...stopped, result: { ...duringDrain, end: "unknown" }, expectedStop: duringDrain };
checkCompletion(queued);
for (const mutation of [{ region: 2 }, { pendingJobs: 0 }, { pendingJobs: undefined }]) {
  assert.throws(() => checkCompletion({ ...queued, result: { ...queued.result, ...mutation } }), /named/);
}
assert.throws(() => checkCompletion({ ...stopped, result: queued.result }), /missing stop position/);

// A matching second attempt must never erase a discrepancy in the first.
const sliced = {
  label: "seed 17",
  cut: { markers: [undefined, "@unit 0", undefined, "@unit 1"] },
  node: { ...node, out: ["@unit 0", "good", "@unit 1", "after"] },
  result: { ...stopped.result, region: 4, out: ["@unit 0", "good", "@unit 1"] },
};
checkSliceStop(sliced);
for (const out of [[], ["@unit 0"], ["@unit 0", "bad", "@unit 1"]]) {
  assert.throws(() => checkSliceStop({ ...sliced, result: { ...sliced.result, out } }), /seed 17/);
}
for (const after of [{ region: 5 }, { region: 0, pendingJobs: 0 }]) {
  checkSliceStop({ ...sliced, result: { ...sliced.result, ...after } });
  assert.throws(
    () => checkSliceStop({ ...sliced, result: { ...sliced.result, ...after, out: ["@unit 0"] } }),
    /seed 17/
  );
}
assert.throws(() => checkSliceStop({ ...sliced, result: { ...sliced.result, region: 3 } }), /no progress/);
