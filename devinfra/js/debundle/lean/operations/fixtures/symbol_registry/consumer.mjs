import { ELEMENT, PORTAL, CONVERTED } from "./entry.mjs";

console.log(ELEMENT === PORTAL, ELEMENT === Symbol.for("app.element"), CONVERTED === ELEMENT, Symbol.keyFor(PORTAL));
