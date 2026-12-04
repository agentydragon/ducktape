// The worker evaluates before the report, so the keyed table runs ahead of it.
/* global report */
var small = "s";
const large = "l";
report(small, large);
var sizes = { [small]: 100, [large]: 1e3, [2 * 3]: "six", [null]: true };
export { sizes };
