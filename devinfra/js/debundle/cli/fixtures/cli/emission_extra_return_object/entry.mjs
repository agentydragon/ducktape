import { label } from "./provider.mjs";

const suffix = "tail";

function makeRecord() {
  return { label, suffix, logger: console };
}

function readLabel() {
  return label;
}

export { makeRecord, readLabel };
