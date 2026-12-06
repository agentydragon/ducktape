// Programs that call host values the model does not answer for (`Told.host` in `Value.lean`). The model hands the
// world the receiver and the arguments; the world's script says what Node's builtin does with them, as requests.
// `hostMembers` are the members of host values that the world reads as host values (`Run.lean`, `Decode.hostRefs`).
// A case with `profile: "open-world-references"` lowers globals as the operations CLI does, as world reads; its
// `hostBindings` are the globals the world reads as host values.
// A host script's registers: 0 is the host value, 1 is `this`, then the arguments, then the answer to each request.
// Every script must be reached (`hostLeft` 0), and the run must agree with Node.
const r = (k) => ["r", k];
const s = (text) => ["s", text];
const bits = (x) => {
  const view = new DataView(new ArrayBuffer(8));
  view.setFloat64(0, x);
  return view.getBigUint64(0).toString(16).padStart(16, "0");
};
const num = (x) => ["d", bits(x)];

export const hostRequestCases = [
  {
    name: "Object.assign copies own properties through the world's requests and returns its target",
    source: `
      const target = { a: 0, keep: "kept" };
      const source = { a: 1, b: "two" };
      const result = Object.assign(target, source);
      console.log(result === target, target.a, target.b, target.keep, source.a);
    `,
    hostMembers: [["Object", "assign"]],
    hostScripts: [
      {
        fn: "Object.assign",
        expectedKeys: [["a", "b"]],
        steps: [
          ["keys", r(3)],
          ["get", r(3), s("a")],
          ["set", r(2), s("a"), r(5)],
          ["get", r(3), s("b")],
          ["set", r(2), s("b"), r(7)],
          ["done", r(2)],
        ],
      },
    ],
  },
  {
    name: "a getter the world reads during Object.assign runs as program code at that point",
    source: `
      const target = {};
      console.log("before");
      Object.assign(target, { get value() { console.log("getter"); return 7; } });
      console.log("after", target.value);
    `,
    hostMembers: [["Object", "assign"]],
    hostScripts: [
      {
        fn: "Object.assign",
        expectedKeys: [["value"]],
        steps: [
          ["keys", r(3)],
          ["get", r(3), s("value")],
          ["set", r(2), s("value"), r(5)],
          ["done", r(2)],
        ],
      },
    ],
  },
  {
    name: "Object.prototype.hasOwnProperty is a host call with the object as receiver",
    source: `
      const proto = { inherited: 1 };
      const o = Object.create(proto);
      o.own = 2;
      const has = Object.prototype.hasOwnProperty;
      console.log(has.call(o, "own"), has.call(o, "inherited"), o.hasOwnProperty("own"));
    `,
    hostMembers: [
      ["Object", "prototype"],
      ["Object.prototype", "hasOwnProperty"],
      ["Object.prototype.hasOwnProperty", "call"],
    ],
    hostScripts: [
      // `has.call(o, key)`: the receiver is `hasOwnProperty`, the arguments `o` and the key.
      {
        fn: "Object.prototype.hasOwnProperty.call",
        expectedKeys: [["own"]],
        steps: [
          ["keys", r(2)],
          ["done", ["b", true]],
        ],
      },
      {
        fn: "Object.prototype.hasOwnProperty.call",
        expectedKeys: [["own"]],
        steps: [
          ["keys", r(2)],
          ["done", ["b", false]],
        ],
      },
      // `o.hasOwnProperty(key)` reaches `Object.prototype`'s own member, with `o` as receiver.
      {
        fn: "Object.prototype.hasOwnProperty",
        expectedKeys: [["own"]],
        steps: [
          ["keys", r(1)],
          ["done", ["b", true]],
        ],
      },
    ],
  },
  {
    name: "a write the world requests throws, and the throw reaches the program's catch through the host call",
    source: `
      const fixed = {};
      Object.defineProperty(fixed, "a", { value: 1, writable: false, enumerable: true });
      try {
        Object.assign(fixed, { a: 2 });
        console.log("not reached");
      } catch (e) {
        console.log("caught", typeof e, fixed.a);
      }
    `,
    hostMembers: [["Object", "assign"]],
    hostScripts: [
      {
        fn: "Object.assign",
        expectedKeys: [["a"]],
        steps: [
          ["keys", r(3)],
          ["get", r(3), s("a")],
          ["set", r(2), s("a"), r(5)],
          ["done", r(2)],
        ],
      },
    ],
  },
  {
    name: "Array.prototype.reduce calls the program's callback back between its reads",
    source: `
      const values = [1, 2, 3];
      const total = values.reduce((sum, value, index) => {
        console.log("step", index, sum, value);
        return sum + value;
      }, 10);
      console.log("total", total);
    `,
    hostScripts: [
      {
        // reduce(callback, 10): HasProperty, Get, then the callback with (accumulator, value, index, array).
        fn: "Array.prototype.reduce",
        steps: [
          ["get", r(1), s("length")],
          ["has", s("0"), r(1)],
          ["get", r(1), s("0")],
          ["call", r(2), ["u"], r(3), r(6), num(0), r(1)],
          ["has", s("1"), r(1)],
          ["get", r(1), s("1")],
          ["call", r(2), ["u"], r(7), r(9), num(1), r(1)],
          ["has", s("2"), r(1)],
          ["get", r(1), s("2")],
          ["call", r(2), ["u"], r(10), r(12), num(2), r(1)],
          ["done", r(13)],
        ],
      },
    ],
  },
  {
    name: "Array.prototype.push writes the program's array through the world's requests",
    source: `
      const registry = ["first"];
      const entry = { name: "entry" };
      const length = registry.push(entry, "last");
      console.log(length, registry.length, registry[1] === entry, registry[2]);
    `,
    hostScripts: [
      {
        // Each append at the length grows the array. The spec's final `Set(O, "length", 3)` changes nothing on an
        // ordinary array, and the model refuses any write of `length` ("a property is defined on an array"), so this
        // world leaves it out.
        fn: "Array.prototype.push",
        steps: [
          ["get", r(1), s("length")],
          ["set", r(1), s("1"), r(2)],
          ["set", r(1), s("2"), r(3)],
          ["done", num(3)],
        ],
      },
    ],
  },
  {
    name: "a throw of the callback propagates through Array.prototype.forEach to the program",
    source: `
      try {
        [1, 2].forEach((value) => {
          console.log("visit", value);
          if (value === 1) throw "stop";
        });
      } catch (e) {
        console.log("caught", e);
      }
    `,
    hostScripts: [
      {
        fn: "Array.prototype.forEach",
        steps: [
          ["get", r(1), s("length")],
          ["has", s("0"), r(1)],
          ["get", r(1), s("0")],
          ["call", r(2), ["u"], r(5), num(0), r(1)],
          ["done", ["u"]],
        ],
      },
    ],
  },
  {
    name: "console.log under the operations CLI's profile is a host call whose world prints, objects included",
    source: `
      const box = { label: "box" };
      console.log("start");
      console.log("object", box);
      console.log("end", box.label);
    `,
    profile: "open-world-references",
    hostBindings: ["console"],
    hostMembers: [["console", "log"]],
    hostScripts: [
      {
        fn: "console.log",
        steps: [
          ["prim", "log", r(2)],
          ["done", ["u"]],
        ],
      },
      {
        // The world inspects the object it is handed and prints what Node's `util.inspect` makes of it.
        fn: "console.log",
        expectedKeys: [["label"]],
        steps: [
          ["keys", r(3)],
          ["get", r(3), s("label")],
          ["prim", "log", r(2), s("{ label: 'box' }")],
          ["done", ["u"]],
        ],
      },
      {
        fn: "console.log",
        steps: [
          ["prim", "log", r(2), r(3)],
          ["done", ["u"]],
        ],
      },
    ],
  },
  {
    name: "new Map() is a host construction whose result stays the world's object",
    source: `
      const key = { id: 1 };
      const map = new Map();
      map.set(key, "value");
      console.log(map.get(key), map.has({ id: 1 }));
    `,
    // The world names its map `map#1` (`["h", name]`); the program reaches its members through the world.
    hostMembers: [
      ["map#1", "set"],
      ["map#1", "get"],
      ["map#1", "has"],
    ],
    hostScripts: [
      // `new Map()`: `this` is the new target.
      { fn: "Map", steps: [["done", ["h", "map#1"]]] },
      { fn: "map#1.set", steps: [["done", r(1)]] },
      { fn: "map#1.get", steps: [["done", s("value")]] },
      { fn: "map#1.has", steps: [["done", ["b", false]]] },
    ],
  },
  {
    name: "typeof of a host value is what the world says it is",
    source: `
      const assign = Object.assign;
      console.log(typeof assign, typeof Object.prototype, typeof assign === "function");
    `,
    hostMembers: [
      ["Object", "assign"],
      ["Object", "prototype"],
    ],
    hostTypes: [
      ["Object.assign", "function"],
      ["Object.prototype", "object"],
    ],
    hostScripts: [],
  },
];
