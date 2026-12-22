// The worker evaluates before the report, so the literals reading `font`
// and `rough` run ahead of it, after allocation-only units.
/* global report */
report("props");
var font = { virgil: 1, excalifont: 5 },
  rough = { artist: 1 },
  fallback = (key) => font[key];
var defaults = { fontFamily: font.excalifont, roughness: rough.artist, size: 20 };
var families = [font.virgil, font.excalifont];
export { defaults, fallback, families, font };
