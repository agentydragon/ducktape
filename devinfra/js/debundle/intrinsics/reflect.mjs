// Compares an extracted realm with the realm of the running Node: every difference, as a list of strings.

/** Intrinsics that no global property path reaches, as the spec defines them (§ 6.1.7.4). */
const ROOTS = {
  "%TypedArray%": () => Object.getPrototypeOf(Int8Array),
  "%ThrowTypeError%": () => Object.getOwnPropertyDescriptor(Function.prototype, "caller").get,
  "%ArrayIteratorPrototype%": () => Object.getPrototypeOf([][Symbol.iterator]()),
  "%StringIteratorPrototype%": () => Object.getPrototypeOf(""[Symbol.iterator]()),
  "%MapIteratorPrototype%": () => Object.getPrototypeOf(new Map()[Symbol.iterator]()),
  "%SetIteratorPrototype%": () => Object.getPrototypeOf(new Set()[Symbol.iterator]()),
  "%RegExpStringIteratorPrototype%": () => Object.getPrototypeOf(/a/[Symbol.matchAll]("")),
  "%IteratorHelperPrototype%": () => Object.getPrototypeOf([].values().map((x) => x)),
  "%WrapForValidIteratorPrototype%": () => Object.getPrototypeOf(Iterator.from({ next() {} })),
  "%GeneratorFunction%": () => Object.getPrototypeOf(function* () {}).constructor,
  "%AsyncGeneratorFunction%": () => Object.getPrototypeOf(async function* () {}).constructor,
  "%AsyncFunction%": () => Object.getPrototypeOf(async function () {}).constructor,
  "%AsyncIteratorPrototype%": () => Object.getPrototypeOf(Object.getPrototypeOf(async function* () {}.prototype)),
};

const keyOf = (key) => (key.str !== undefined ? key.str : Symbol[key.symbol]);
const show = (key) => (key.str !== undefined ? key.str : `[Symbol.${key.symbol}]`);

export function compare(realm, global = globalThis) {
  const problems = [];
  const values = new Map(Object.entries(ROOTS).map(([id, get]) => [id, get()]));
  const byId = new Map(realm.objects.map((o) => [o.id, o]));

  const expectValue = (where, expected, actual) => {
    if (expected.intrinsic !== undefined) {
      const known = values.get(expected.intrinsic);
      if (known === undefined) values.set(expected.intrinsic, actual);
      else if (known !== actual) problems.push(`${where}: not ${expected.intrinsic}`);
    } else if (expected.string !== undefined) {
      if (actual !== expected.string)
        problems.push(`${where}: ${JSON.stringify(actual)}, spec ${JSON.stringify(expected.string)}`);
    } else if (expected.number !== undefined) {
      if (!Object.is(actual, expected.number)) problems.push(`${where}: ${actual}, spec ${expected.number}`);
    } else if (expected.symbol !== undefined) {
      if (actual !== Symbol[expected.symbol]) problems.push(`${where}: not Symbol.${expected.symbol}`);
    } else if (expected.boolean !== undefined) {
      if (actual !== expected.boolean) problems.push(`${where}: ${actual}, spec ${expected.boolean}`);
    } else if (expected.undefined) {
      if (actual !== undefined) problems.push(`${where}: not undefined`);
    } else if (expected.globalThis) {
      if (actual !== global) problems.push(`${where}: not globalThis`);
    } else throw new Error(`unknown value ${JSON.stringify(expected)}`);
  };

  const compareProperties = (where, target, properties, implied = []) => {
    const own = new Set(Reflect.ownKeys(target));
    const expectedKeys = new Set(properties.map((p) => keyOf(p.key)));
    for (const key of own) {
      if (expectedKeys.has(key) || implied.includes(key)) continue;
      problems.push(`${where}.${String(key)}: not in the spec`);
    }
    for (const p of properties) {
      const at = `${where}.${show(p.key)}`;
      const d = Object.getOwnPropertyDescriptor(target, keyOf(p.key));
      if (!d) {
        problems.push(`${at}: missing`);
        continue;
      }
      if (p.type === "data") {
        if (!("value" in d)) problems.push(`${at}: accessor, spec data`);
        else {
          expectValue(at, p.value, d.value);
          if (d.writable !== p.writable) problems.push(`${at}: writable ${d.writable}`);
        }
      } else {
        if ("value" in d) problems.push(`${at}: data, spec accessor`);
        else
          for (const role of ["get", "set"]) {
            const spec = p[role];
            const actual = d[role];
            if (!spec) {
              if (actual !== undefined) problems.push(`${at}: has ${role}`);
            } else if (spec.intrinsic) expectValue(`${at} ${role}`, spec, actual);
            else if (typeof actual !== "function") problems.push(`${at}: no ${role}`);
            else checkFunction(`${at} ${role}`, actual, spec, true);
          }
      }
      if (d.enumerable !== p.enumerable) problems.push(`${at}: enumerable ${d.enumerable}`);
      if (d.configurable !== p.configurable) problems.push(`${at}: configurable ${d.configurable}`);
    }
  };

  const checkFunction = (where, target, fn, accessor) => {
    for (const [key, value] of [
      ["length", fn.length],
      ["name", fn.name],
    ]) {
      const d = Object.getOwnPropertyDescriptor(target, key);
      if (!d) problems.push(`${where}: no ${key}`);
      else {
        if (d.value !== value)
          problems.push(`${where}.${key}: ${JSON.stringify(d.value)}, spec ${JSON.stringify(value)}`);
        if (d.writable || d.enumerable || d.configurable !== fn.configurable)
          problems.push(`${where}.${key}: attributes`);
      }
    }
    if (accessor) {
      const extra = Reflect.ownKeys(target).filter((k) => k !== "length" && k !== "name");
      if (extra.length) problems.push(`${where}: own ${extra.map(String)}`);
    }
  };

  compareProperties("global", global, realm.global.properties);
  // Objects become reachable through properties of objects already resolved.
  let pending = realm.objects;
  for (;;) {
    const next = pending.filter((o) => !values.has(o.id));
    for (const o of pending.filter((o) => values.has(o.id))) {
      const target = values.get(o.id);
      const proto = Object.getPrototypeOf(target);
      if (o.proto === null ? proto !== null : values.get(o.proto) !== undefined && values.get(o.proto) !== proto)
        problems.push(`${o.id}: [[Prototype]] is not ${o.proto}`);
      if (Object.isExtensible(target) !== o.extensible) problems.push(`${o.id}: extensible ${!o.extensible}`);
      const k = o.kind;
      if (k.function) {
        if (typeof target !== "function") problems.push(`${o.id}: not a function`);
        else checkFunction(o.id, target, k.function, false);
      } else if (typeof target === "function") problems.push(`${o.id}: a function`);
      // ArrayCreate(0) and StringCreate("") give "length" +0 (writable only for the Array).
      const lengthOf = k.array || k.string ? Object.getOwnPropertyDescriptor(target, "length") : undefined;
      if (k.array && !Array.isArray(target)) problems.push(`${o.id}: not an Array`);
      if (
        lengthOf &&
        (lengthOf.value !== 0 || lengthOf.writable !== !!k.array || lengthOf.enumerable || lengthOf.configurable)
      )
        problems.push(`${o.id}.length: not an empty ${k.array ? "Array" : "String"}`);
      if (k.string && String.prototype.valueOf.call(target) !== "") problems.push(`${o.id}: not ""`);
      if (k.boolean !== undefined && Boolean.prototype.valueOf.call(target) !== k.boolean)
        problems.push(`${o.id}: not ${k.boolean}`);
      if (k.number !== undefined && !Object.is(Number.prototype.valueOf.call(target), k.number))
        problems.push(`${o.id}: not ${k.number}`);
      if (k.immutablePrototype && Reflect.setPrototypeOf(target, {}))
        problems.push(`${o.id}: [[Prototype]] is mutable`);
      compareProperties(
        o.id,
        target,
        o.properties,
        k.function || k.array || k.string ? ["length", ...(k.function ? ["name"] : [])] : []
      );
    }
    if (next.length === pending.length) {
      for (const o of next) problems.push(`${o.id}: unreachable`);
      break;
    }
    pending = next;
  }
  for (const [id] of values) if (!byId.has(id)) problems.push(`${id}: not extracted`);
  return problems;
}
