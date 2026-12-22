import { first, second } from "./relay.mjs";
import { writeLeft as setFirst, writeRight as setSecond } from "./provider.mjs";

const snapshot = first;
export { first, second, snapshot, setFirst, setSecond };
