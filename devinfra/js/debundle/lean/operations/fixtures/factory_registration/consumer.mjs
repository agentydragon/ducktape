import assert from "node:assert/strict";
import { feature } from "./entry.mjs";

const { factories, calls } = feature;
assert.equal(calls.count, 0);
assert.equal(factories.other(), factories.registered);
assert.equal(factories.registered, factories.inline);

const receiver = {};
const input = {};
const observed = factories.inline.call(receiver, input);
assert.equal(observed.owner, receiver);
assert.equal(observed.input, input);
assert.equal(observed.label, "feature");

const first = feature.request(input);
assert.equal(first.owner, factories);
assert.equal(first.input, input);
assert.equal(first.label, "feature");
assert.equal(feature.request({}), first);
assert.equal(calls.count, 1);
