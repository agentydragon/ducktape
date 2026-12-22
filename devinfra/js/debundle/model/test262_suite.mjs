import { runTest262Conformance } from "./test262_conformance.mjs";

runTest262Conformance(process.env.TEST262_SUITE, process.argv.slice(2));
