// Programs that call host values the model does not answer for (`Told.host` in `Value.lean`). The model hands the
// world the receiver and the arguments; the world's script says what Node's builtin does with them, as requests.
// `hostMembers` are the members of host values that the world reads as host values (`Run.lean`, `Decode.hostRefs`).
// A case with `profile: "open-world-references"` lowers globals as the operations CLI does, as world reads; its
// `hostBindings` are the globals the world reads as host values.
// A host script's registers: 0 is the host value, 1 is `this`, then the arguments, then the answer to each request.
// Every script must be reached (`hostLeft` 0), and the run must agree with Node.
const r = (k) => ["r", k];
const s = (text) => ["s", text];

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
];
