// Reads the built-in objects of a realm from ECMA-262 `spec.html` (clauses 19–28, Annex B.2).
// The result is the initial object graph CreateIntrinsics and SetDefaultGlobalBindings build:
// every intrinsic object with its [[Prototype]], kind and own properties, and the global object's properties.
// The extraction fails on any clause it cannot read, so a new spec revision cannot drop a property silently.

const strip = (html) =>
  html
    .replace(/<sup>/g, "^")
    .replace(/<[^>]+>/g, "")
    .replace(/&hellip;/g, "…")
    .replace(/&amp;/g, "&")
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/\s+/g, " ")
    .trim();

/** Spec text without its markup emphasis: `*"length"*` reads `"length"`, `` `Array.prototype` `` reads `Array.prototype`. */
const plain = (text) => text.replace(/[*`]/g, "").replace(/𝔽/g, "");

/** The `emu-clause`/`emu-annex` tree. Each clause keeps the HTML of its own body without its subclauses. */
function clauseTree(html) {
  const token = /<(emu-clause|emu-annex)\b([^>]*)>|<\/(?:emu-clause|emu-annex)>/g;
  const root = { id: null, attrs: "", children: [], parts: [], parent: null };
  let current = root;
  let last = 0;
  for (const m of html.matchAll(token)) {
    current.parts.push(html.slice(last, m.index));
    last = m.index + m[0].length;
    if (m[1]) {
      const clause = { id: /\bid="([^"]*)"/.exec(m[2])?.[1], attrs: m[2], children: [], parts: [], parent: current };
      current.children.push(clause);
      current = clause;
    } else {
      current = current.parent;
    }
  }
  const finish = (c) => {
    const own = c.parts.join("");
    c.heading = strip(/<h1>([\s\S]*?)<\/h1>/.exec(own)?.[1] ?? "");
    c.body = own.replace(/<h1>[\s\S]*?<\/h1>/, "");
    c.text = plain(strip(c.body.replace(/<emu-note[\s\S]*?<\/emu-note>/g, "")));
    delete c.parts;
    c.children.forEach(finish);
  };
  finish(root);
  return root;
}

function* walk(clause) {
  yield clause;
  for (const c of clause.children) yield* walk(c);
}

const byId = (root, id) => {
  for (const c of walk(root)) if (c.id === id) return c;
  throw new Error(`spec.html has no clause ${id}`);
};

/** Rows of the table with this id: each row is a list of cell HTML. */
function tableRows(html, id) {
  const start = html.indexOf(`<emu-table id="${id}"`);
  if (start < 0) throw new Error(`spec.html has no table ${id}`);
  const table = html.slice(start, html.indexOf("</emu-table>", start));
  return [...table.matchAll(/<tr>([\s\S]*?)<\/tr>/g)]
    .map((row) => [...row[1].matchAll(/<td>([\s\S]*?)<\/td>/g)].map((cell) => cell[1]))
    .filter((cells) => cells.length > 0);
}

/** `Foo`, `%Foo.bar%`, `_TypedArray_` followed by `.key` and ` [ %Symbol.x% ]` steps. */
const PATH = /^(%[\w.]+%|_\w+_|[A-Za-z$][\w$]*)((?:\.[A-Za-z_$][\w$]*| \[ %Symbol\.\w+% \])*)$/;

function parsePath(text) {
  const m = PATH.exec(text);
  if (!m) return null;
  const steps = [...m[2].matchAll(/\.([\w$]+)| \[ %Symbol\.(\w+)% \]/g)].map((s) =>
    s[1] !== undefined ? { str: s[1] } : { symbol: s[2] }
  );
  return { root: m[1], steps };
}

const keyText = (key) => (key.str !== undefined ? key.str : `[Symbol.${key.symbol}]`);
const sameKey = (a, b) => a.str === b.str && a.symbol === b.symbol;

/** The intrinsic named by a root and `.key` steps: `%TypedArray%` + `.prototype` is `%TypedArray.prototype%`. */
const intrinsicOf = (root, steps) =>
  `%${root.replace(/^%|%$/g, "")}${steps.map((s) => (s.str !== undefined ? `.${s.str}` : `[%Symbol.${s.symbol}%]`)).join("")}%`;

const ATTRIBUTES_DATA =
  /\{ \[\[Writable\]\]: (true|false), \[\[Enumerable\]\]: (true|false), \[\[Configurable\]\]: (true|false) \}/;
const ATTRIBUTES_ACCESSOR = /\{ \[\[Enumerable\]\]: (true|false), \[\[Configurable\]\]: (true|false) \}/;

/** The Number a value sentence states: `+0`, `1`, `+∞`, `NaN`, or `approximately 2.718281828459045`. */
function numberIn(text) {
  let m;
  if ((m = /\b(?:is|value is) ([+-]?)∞/.exec(text))) return m[1] === "-" ? -Infinity : Infinity;
  if (/\bis NaN\b/.test(text)) return NaN;
  if ((m = /approximately (\d+(?:\.\d+)?)(?: × 10\^(-?\d+))?/.exec(text))) return Number(`${m[1]}e${m[2] ?? 0}`);
  if ((m = /\b(?:is|value is) ([+-]?\d+)(?![\d.])/.exec(text))) return Number(m[1]);
  return null;
}

const DEFAULT_DATA = { writable: true, enumerable: false, configurable: true };
const DEFAULT_ACCESSOR = { enumerable: false, configurable: true };

/** `length` per ECMA-262 § 18: the required parameters of the heading, before any optional `[` and without rest. */
function headingLength(params) {
  const required = params.split("[")[0];
  return [...required.matchAll(/(\.\.\.)?_\w+_/g)].filter((p) => !p[1]).length;
}

export function extract(html) {
  const root = clauseTree(html);
  const builtIns = byId(root, "sec-ecmascript-standard-built-in-objects").parent;
  const scopes = [
    byId(root, "sec-global-object"),
    ...between(builtIns, "sec-global-object", "sec-memory-model"),
    byId(root, "sec-%throwtypeerror%"),
    byId(root, "sec-additional-built-in-properties"),
  ];
  const globalClauses = [byId(root, "sec-global-object"), byId(root, "sec-additional-properties-of-the-global-object")];
  const inGlobal = (clause) => {
    for (let c = clause; c; c = c.parent) if (globalClauses.includes(c)) return true;
    return false;
  };

  // Generic families: _NativeError_ over § 20.5.5, _TypedArray_ over Table 71.
  const nativeErrors = byId(root, "sec-native-error-types-used-in-this-standard").children.map((c) => c.heading);
  const typedArrays = tableRows(html, "table-the-typedarray-constructors").map((cells) => ({
    name: strip(cells[0].split("<br>")[0]),
    elementSize: Number(strip(cells[2])),
  }));
  const families = {
    _NativeError_: nativeErrors,
    _TypedArray_: typedArrays.map((t) => t.name),
  };
  const expand = (root) => families[root] ?? [root];

  // Object descriptions: "The Array prototype object:" with bullets "is %Array.prototype%." and so on.
  const descriptions = new Map();
  for (const scope of scopes) {
    for (const clause of walk(scope)) {
      for (const m of clause.body.matchAll(/<p>((?:(?!<\/p>)[^])*?):<\/p>\s*<ul>((?:(?!<\/ul>)[^])*)<\/ul>/g)) {
        const label = plain(strip(m[1]));
        const lm = /^(?:The|Each) (.*?)(?:s)?$/.exec(label);
        if (!lm || !/(constructor|object)$/.test(lm[1]) || /^global object$/.test(lm[1])) continue;
        const facts = descriptions.get(lm[1]) ?? [];
        facts.push(...[...m[2].matchAll(/<li>([\s\S]*?)<\/li>/g)].map((li) => plain(strip(li[1]))));
        descriptions.set(lm[1], facts);
      }
    }
  }

  const objects = new Map();
  const labelIds = new Map();
  for (const [label, facts] of descriptions) {
    const generic = /_\w+_/.exec(label)?.[0];
    for (const member of generic ? families[generic] : [label]) {
      const memberLabel = label.replace(generic ?? "\0", member);
      const dfn = facts.map((f) => /^is (%[\w.]+%)\.$/.exec(f)?.[1]).find(Boolean);
      const id = dfn?.replace(generic ?? "\0", member) ?? defaultId(memberLabel);
      if (!id) throw new Error(`no intrinsic for ${JSON.stringify(memberLabel)}`);
      labelIds.set(memberLabel, id);
      const word = generic?.slice(1, -1);
      const substituted = facts.map((f) =>
        generic ? f.replaceAll(generic, member).replace(new RegExp(`"${word}"`, "g"), `"${member}"`) : f
      );
      objects.set(id, describe(id, memberLabel, substituted, member));
    }
  }
  for (const label of [...labelIds.keys()]) {
    const nameId = /^(%\w+%) object$/.exec(label)?.[1];
    if (nameId) labelIds.set(nameId, labelIds.get(label));
  }
  const resolve = (name) => labelIds.get(name) ?? (objects.has(name) ? name : null);

  const global = { properties: [] };

  const ownerOf = (path, member) => {
    const steps = path.steps.slice(0, -1);
    const base = resolve(member.startsWith("%") ? member : `%${member}%`) ?? `%${member}%`;
    const id = steps.length ? intrinsicOf(base, steps) : base;
    return resolve(id) ?? id;
  };

  const propertiesOf = (ownerId) => {
    const owner = objects.get(ownerId);
    if (!owner) throw new Error(`property of unknown intrinsic ${ownerId}`);
    return owner.properties;
  };

  const add = (properties, property, clause) => {
    const existing = properties.find((p) => sameKey(p.key, property.key));
    // `Object.prototype.__proto__` states the attributes; its get and set subclauses add the functions.
    if (
      existing?.type === "accessor" &&
      property.type === "accessor" &&
      !(property.get && existing.get) &&
      !(property.set && existing.set)
    ) {
      existing.get ??= property.get;
      existing.set ??= property.set;
      return;
    }
    if (existing) throw new Error(`${clause.id}: ${keyText(property.key)} is defined twice`);
    properties.push(property);
  };

  const attributesIn = (text, fallback) => {
    const d = ATTRIBUTES_DATA.exec(text);
    if (d) return { writable: d[1] === "true", enumerable: d[2] === "true", configurable: d[3] === "true" };
    const a = ATTRIBUTES_ACCESSOR.exec(text);
    if (a) return { enumerable: a[1] === "true", configurable: a[2] === "true" };
    return fallback;
  };

  const explicitLength = (text) => /The "length" property of this (?:function|method) is (\d+)/.exec(text)?.[1] ?? null;
  const explicitName = (text) =>
    /The (?:initial )?value of the "name" property of this (?:function|method) is "([^"]*)"/.exec(text)?.[1] ?? null;

  const valueIn = (clause, path, member, ownerId) => {
    const text = clause.text;
    let m;
    if ((m = /is the well-known symbol %Symbol\.(\w+)%/.exec(text))) return { symbol: m[1] };
    if ((m = /is the String value "([^"]*)"/.exec(text))) return { string: m[1] };
    if (/^The initial value of .{1,100}? is the empty String\./.test(text)) return { string: "" };
    if ((m = /^The initial value of \S+ is "([^"]*)"\./.exec(text))) return { string: m[1] };
    // _NativeError_.prototype.constructor and .name (§ 20.5.6.3).
    if (/for a given _\w+_ constructor is the constructor itself/.test(text)) return { intrinsic: `%${member}%` };
    if (/is the String value consisting of the name of the constructor/.test(text)) return { string: member };
    if (/\[\[GlobalEnv\]\]\.\[\[GlobalThisValue\]\]/.test(text)) return { globalThis: true };
    if (/\bElement Size value specified in/.test(text))
      return { number: typedArrays.find((t) => t.name === member).elementSize };
    if (/is an object created by the following steps/.test(text)) {
      const id = intrinsicOf(ownerId, [path.steps.at(-1)]);
      const keys = [...clause.body.matchAll(/CreateDataPropertyOrThrow\(_\w+_, \*"(\w+)"\*, \*true\*\)/g)];
      if (!/OrdinaryObjectCreate\(\*null\*\)/.test(clause.body) || keys.length === 0)
        throw new Error(`${clause.id}: unreadable object creation`);
      objects.set(id, {
        id,
        proto: null,
        extensible: true,
        kind: { ordinary: true },
        // CreateDataPropertyOrThrow: writable, enumerable and configurable.
        properties: keys.map((k) => ({
          type: "data",
          key: { str: k[1] },
          value: { boolean: true },
          writable: true,
          enumerable: true,
          configurable: true,
        })),
      });
      return { intrinsic: id };
    }
    const ref =
      /value of .{1,80}? is (%[\w.]+%)/.exec(text)?.[1] ??
      /value of .{1,80}? is (?:the|a) (.+? (?:prototype|constructor)(?: intrinsic)? object)\b/.exec(text)?.[1];
    if (ref) {
      const name = ref
        .replace(/^corresponding /, "")
        .replace(/ intrinsic object$/, " object")
        .replace(/_\w+_/, member);
      // Checked once every clause is read: a method may name one defined later (Set.prototype.keys).
      return { intrinsic: resolve(name) ?? resolve(name.replace(/ object$/, "")) ?? name, clause: clause.id };
    }
    if (/^The value of [\w.$]+ is undefined/.test(text)) return { undefined: true };
    const number = numberIn(text);
    if (number !== null) return { number };
    throw new Error(`${clause.id}: unreadable value of ${clause.heading}: ${text.slice(0, 200)}`);
  };

  for (const scope of scopes) {
    for (const clause of walk(scope)) {
      // Abstract operations: typed (`type="abstract operation"`) or shorthands with an `aoid`.
      if (/\b(?:type|aoid)="/.test(clause.attrs) || clause.heading === "") continue;
      const h = clause.heading;
      let m;
      if ((m = /^(get|set) (.+?)(?: \( \))?$/.exec(h)) && parsePath(m[2])) {
        const path = parsePath(m[2]);
        const key = path.steps.at(-1);
        for (const member of expand(path.root)) {
          const ownerId = ownerOf(path, member);
          const name = explicitName(clause.text) ?? `${m[1]} ${keyText(key)}`;
          // The spec does not name accessor functions; `get %Map.prototype.size%` names this one.
          const fnId = `${m[1]} ${intrinsicOf(ownerId, [key])}`;
          objects.set(fnId, builtinFunction(fnId, name, m[1] === "get" ? 0 : 1));
          add(
            propertiesOf(ownerId),
            { type: "accessor", key, [m[1]]: { intrinsic: fnId }, ...DEFAULT_ACCESSOR },
            clause
          );
        }
      } else if ((m = /^(.+?) \((.*)\)$/.exec(h)) && parsePath(m[1])) {
        const path = parsePath(m[1]);
        const params = m[2];
        if (path.steps.length === 0) {
          for (const member of expand(path.root)) {
            const id = resolve(member.startsWith("%") ? member : `%${member}%`);
            if (inGlobal(clause)) {
              if (/^ \. \. \. $/.test(params)) {
                if (!id) throw new Error(`${clause.id}: unknown constructor ${member}`);
                add(
                  global.properties,
                  { type: "data", key: { str: member }, value: { intrinsic: id }, ...DEFAULT_DATA },
                  clause
                );
              } else {
                const fnId = `%${member}%`;
                objects.set(
                  fnId,
                  builtinFunction(fnId, member, Number(explicitLength(clause.text) ?? headingLength(params)))
                );
                add(
                  global.properties,
                  { type: "data", key: { str: member }, value: { intrinsic: fnId }, ...DEFAULT_DATA },
                  clause
                );
              }
            } else if (id && objects.get(id).kind.function) {
              const fn = objects.get(id).kind.function;
              fn.headingLength ??= Number(explicitLength(clause.text) ?? headingLength(params));
            } else if (member === "%ThrowTypeError%") {
              // § 10.2.4.1: anonymous, not extensible, "length" and "name" not configurable.
              const fn = builtinFunction(member, "", Number(explicitLength(clause.text) ?? headingLength(params)));
              const fixed = (key) =>
                new RegExp(
                  `The "${key}" property of this function has the attributes \\{ \\[\\[Writable\\]\\]: false, \\[\\[Enumerable\\]\\]: false, \\[\\[Configurable\\]\\]: false \\}`
                ).test(clause.text);
              if (
                !/The value of the \[\[Extensible\]\] internal slot of this function is false/.test(clause.text) ||
                !fixed("length") ||
                !fixed("name")
              )
                throw new Error(`${clause.id}: %ThrowTypeError% is no longer frozen`);
              fn.extensible = false;
              fn.kind.function.configurable = false;
              objects.set(member, fn);
            } else {
              throw new Error(`${clause.id}: call heading of unknown constructor ${member}`);
            }
          }
          continue;
        }
        const key = path.steps.at(-1);
        for (const member of expand(path.root)) {
          const ownerId = ownerOf(path, member);
          const attributes = attributesIn(clause.text, DEFAULT_DATA);
          if (/^The initial value of (?:the )?\S+ property is %[\w.]+%/.test(clause.text)) {
            add(
              propertiesOf(ownerId),
              { type: "data", key, value: valueIn(clause, path, member, ownerId), ...attributes },
              clause
            );
            continue;
          }
          const fnId = intrinsicOf(ownerId, [key]);
          const name = explicitName(clause.text) ?? keyText(key);
          objects.set(fnId, builtinFunction(fnId, name, Number(explicitLength(clause.text) ?? headingLength(params))));
          add(propertiesOf(ownerId), { type: "data", key, value: { intrinsic: fnId }, ...attributes }, clause);
        }
      } else if (parsePath(h) && (parsePath(h).steps.length > 0 || inGlobal(clause))) {
        const path = parsePath(h);
        if (path.steps.length === 0) {
          // Value and other properties of the global object.
          const value =
            /^(%\w+%)$/.test(`%${h}%`) && resolve(`%${h}%`) && !/value of/.test(clause.text)
              ? { intrinsic: resolve(`%${h}%`) }
              : valueIn(clause, path, h, null);
          add(
            global.properties,
            { type: "data", key: { str: h }, value, ...attributesIn(clause.text, DEFAULT_DATA) },
            clause
          );
          continue;
        }
        const key = path.steps.at(-1);
        if (/is an accessor property/.test(clause.text) && !/set accessor function is undefined/.test(clause.text)) {
          // `Object.prototype.__proto__`: the attributes here, the functions in the get and set subclauses.
          for (const member of expand(path.root)) {
            add(
              propertiesOf(ownerOf(path, member)),
              { type: "accessor", key, ...attributesIn(clause.text, DEFAULT_ACCESSOR) },
              clause
            );
          }
          continue;
        }
        for (const member of expand(path.root)) {
          const ownerId = ownerOf(path, member);
          const value = valueIn(clause, path, member, ownerId);
          add(propertiesOf(ownerId), { type: "data", key, value, ...attributesIn(clause.text, DEFAULT_DATA) }, clause);
        }
      }
    }
  }

  // AddRestrictedFunctionProperties(%Function.prototype%) (§ 10.2.4): "caller" and "arguments" accessors whose
  // get and set are both %ThrowTypeError%.
  const restricted = byId(root, "sec-addrestrictedfunctionproperties").body;
  for (const key of ["caller", "arguments"]) {
    if (
      !new RegExp(
        `DefinePropertyOrThrow\\(_F_, \\*"${key}"\\*, PropertyDescriptor \\{ \\[\\[Get\\]\\]: _thrower_, \\[\\[Set\\]\\]: _thrower_, \\[\\[Enumerable\\]\\]: \\*false\\*, \\[\\[Configurable\\]\\]: \\*true\\* \\}\\)`
      ).test(restricted)
    )
      throw new Error(`AddRestrictedFunctionProperties no longer defines ${key} as before`);
    propertiesOf("%Function.prototype%").push({
      type: "accessor",
      key: { str: key },
      get: { intrinsic: "%ThrowTypeError%" },
      set: { intrinsic: "%ThrowTypeError%" },
      ...DEFAULT_ACCESSOR,
    });
  }

  for (const object of objects.values()) finishFunction(object);
  for (const property of [...[...objects.values()].flatMap((o) => o.properties), ...global.properties]) {
    for (const v of [property.value, property.get, property.set]) {
      if (v?.intrinsic === undefined) continue;
      v.intrinsic = resolve(v.intrinsic) ?? v.intrinsic;
      if (!objects.has(v.intrinsic)) throw new Error(`${v.clause}: unknown intrinsic ${v.intrinsic}`);
      delete v.clause;
    }
  }
  return { objects: [...objects.values()], global };
}

/** Clauses 20–28: the siblings strictly after `firstId` and before `endId`. */
const between = (parent, firstId, endId) => {
  const i = parent.children.findIndex((c) => c.id === firstId);
  const j = parent.children.findIndex((c) => c.id === endId);
  if (i < 0 || j < i) throw new Error(`no clauses between ${firstId} and ${endId}`);
  return parent.children.slice(i + 1, j);
};

/** Intrinsics the spec describes only by label: "The Array constructor" is %Array%. */
function defaultId(label) {
  const m = /^(%?[\w.]+%?) (constructor|prototype object|object|intrinsic object)$/.exec(label);
  if (!m) return null;
  const base = m[1].replace(/^%|%$/g, "");
  return m[2] === "prototype object" ? `%${base}.prototype%` : `%${base}%`;
}

function builtinFunction(id, name, length) {
  return {
    id,
    proto: "%Function.prototype%",
    extensible: true,
    kind: { function: { name, length, configurable: true } },
    properties: [],
  };
}

/** Exotic kinds and internal slots of intrinsic objects (§ 20–28): the forms the spec uses, and nothing else. */
const KINDS = [
  [/^is an Array exotic object\b/, { array: true }],
  [/^is a String exotic object\b/, { string: true }],
  [/^has a \[\[StringData\]\] internal slot whose value is the empty String\.$/, { string: true }],
  [
    /^is itself a Boolean object; it has a \[\[BooleanData\]\] internal slot with the value false\.$/,
    { boolean: false },
  ],
  [/^is itself a Number object; it has a \[\[NumberData\]\] internal slot with the value \+0\.$/, { number: 0 }],
  [
    /^has the internal methods defined for ordinary objects, except for the \[\[SetPrototypeOf\]\] method, which is as defined in \. \(Thus, it is an immutable prototype exotic object\.\)$/,
    { immutablePrototype: true },
  ],
];

function describe(id, label, facts, member) {
  const object = { id, proto: "%Object.prototype%", extensible: true, kind: { ordinary: true }, properties: [] };
  for (const fact of facts) {
    let m;
    if ((m = /^has a \[\[Prototype\]\] internal slot whose value is (%[\w.]+%|null)\.$/.exec(fact)))
      object.proto = m[1] === "null" ? null : m[1];
    const kind = KINDS.find(([re]) => re.test(fact));
    if (kind) object.kind = { ...(object.kind.ordinary ? {} : object.kind), ...kind[1] };
    else if (
      /^(?:is an?|is itself|has an?) /.test(fact) &&
      /exotic object|internal slot (?:with the value|whose value is (?!%|null))/.test(fact) &&
      !/\[\[(?:Prototype|Extensible)\]\]/.test(fact)
    )
      throw new Error(`${id}: unread fact ${JSON.stringify(fact)}`);
  }
  if (Object.keys(object.kind).length > 1) throw new Error(`${id}: several kinds ${JSON.stringify(object.kind)}`);
  const constructor = /constructor$/.test(label) || /intrinsic object$/.test(label);
  const callableProto = facts.includes("is itself a built-in function object.");
  if (constructor || callableProto) {
    object.proto = facts.some((f) => /\[\[Prototype\]\]/.test(f)) ? object.proto : "%Function.prototype%";
    if (!object.kind.ordinary) throw new Error(`${id}: a function cannot also be ${JSON.stringify(object.kind)}`);
    const named =
      facts
        .map((f) => /^has a "name" property whose value is (?:the String value )?"([^"]*)"\.$/.exec(f)?.[1])
        .find((x) => x !== undefined) ??
      (facts.includes('has a "name" property whose value is the empty String.') ? "" : undefined);
    const name = named ?? (member.startsWith("%") ? member.slice(1, -1) : member).split(" ")[0];
    const length = facts.map((f) => /^has a "length" property whose value is ([+-]?\d+)\.$/.exec(f)?.[1]).find(Boolean);
    object.kind = { function: { name, length: length === undefined ? undefined : Number(length), configurable: true } };
  }
  return object;
}

function finishFunction(object) {
  const fn = object.kind.function;
  if (fn) {
    fn.length ??= fn.headingLength;
    if (fn.length === undefined) throw new Error(`no length for ${object.id}`);
    delete fn.headingLength;
  }
}
