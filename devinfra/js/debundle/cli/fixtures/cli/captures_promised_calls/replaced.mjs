const custom = () => "custom";
const tag = () => Symbol.for("node");
const replaced = (Symbol.for = custom);
const kind = tag();
export { kind, replaced };
