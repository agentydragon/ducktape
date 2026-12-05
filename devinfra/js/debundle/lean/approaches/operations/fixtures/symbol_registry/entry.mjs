!(function () {
  console.log("prologue");
})();
var ELEMENT = Symbol.for("app.element");
var PORTAL = Symbol.for("app.element");
var CONVERTED = Symbol.for({ toString: () => "app.element" });
export { ELEMENT, PORTAL, CONVERTED };
