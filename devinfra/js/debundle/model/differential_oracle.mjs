import assert from "node:assert/strict";

// Only deliberately sliced generator jobs may encounter an unplanned boundary.
function checkStop({ label, result, node, expectedStop }, drain = expectedStop?.pendingJobs !== undefined) {
  const { detail, out, region, left } = result;
  assert.equal(result.end, "unknown", label);
  assert(detail && !/^(model|world):/.test(detail), `${label}: invalid stop: ${detail}`);
  // A stop outside the unit schedule must be expected explicitly, or come after every unit of a sliced program.
  if (drain) {
    assert.equal(region, 0, `${label}: expected a stop outside the unit schedule`);
    assert(Number.isInteger(result.pendingJobs) && result.pendingJobs >= 0, `${label}: missing job queue`);
  } else {
    assert(Number.isInteger(region) && region > 0, `${label}: missing stop position`);
  }
  assert(out.length > 0, `${label}: stopped without progress at ${region}: ${detail}`);
  assert.deepEqual(out, node.out.slice(0, out.length), `${label}: differs before stop at ${region}: ${detail}`);
  if (expectedStop) {
    const boundary = { detail, region, left, out };
    if (drain) boundary.pendingJobs = result.pendingJobs;
    assert.deepEqual(boundary, expectedStop, `${label}: wrong replay boundary`);
  }
}

export function checkCompletion(job) {
  const { label, result, node, expectEnd, expectedStop } = job;
  if (expectEnd === "unknown") {
    assert(expectedStop, `${label}: missing boundary`);
    checkStop(job);
    return;
  }
  assert(!expectedStop, `${label}: unexpected boundary specification`);
  assert(["normal", "throw"].includes(result.end), `${label}: ${result.end}: ${result.detail}`);
  if (expectEnd != null) assert.equal(result.end, expectEnd, label);
  if (result.end === "normal") assert.equal(result.pendingJobs, 0, `${label}: unfinished job drain`);
  assert.equal(result.end, node.end, label);
  assert.equal(result.detail, node.detail, label);
  assert.deepEqual(result.out, node.out, label);
}

// Called before the slicer can replace a failed attempt with a smaller job.
export function checkSliceStop(job) {
  const { label, cut, result } = job;
  const drain = result.region === 0;
  checkStop(job, drain);
  // The observers and the job drain follow the last unit.
  const afterUnits = drain || result.region > cut.markers.length;
  const marker = afterUnits ? cut.markers.at(-1) : cut.markers[result.region - 1];
  assert(marker && result.out.includes(marker), `${label}: no progress into region ${result.region}: ${result.detail}`);
}
