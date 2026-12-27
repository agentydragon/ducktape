// Programs for `differential.mjs`, for what the generator rarely writes. Each runs in Node and in the model and must
// print the same and end the same way. A case with `end: "unknown"` uses a value of the host that the model has no
// rule for (`allowHost`) or an operation the model leaves to the host. `expectedStop` pins the statement, reason,
// how much of the recording was consumed, and the output prefix.
export const inheritanceCases = [
  {
    name: "nested branches select one super call and run their own statements after it",
    source: `
      class Base {
        constructor(...values) { console.log("base", values.length, values[0]); this.values = values; }
      }
      class Derived extends Base {
        field = console.log("field");
        constructor(first, second) {
          const prefix = "p";
          if (first === "text") super(...[prefix, second]);
          else {
            let { name, late, ...others } = first;
            if (late) { let extra = name + "!"; super(extra); this.extra = extra; }
            else super(name, 1, 2);
            console.log("after inner", this.values.length, others.kept);
            this.late = () => [name, arguments.length, new.target === Derived, this === other];
          }
          console.log("tail", prefix, this.extra);
        }
      }
      let other = new Derived("text", "q");
      console.log(other.late);
      for (const late of [true, false]) {
        other = new Derived({ name: "n", late, kept: 3 });
        const [name, count, target, same] = other.late();
        console.log(name, count, target, same);
      }
    `,
  },
  {
    name: "statements after a branch's super call throw, and a branch reads its receiver too early",
    source: `
      class Base { constructor(value) { console.log("base", value); } }
      class Derived extends Base {
        constructor(kind) {
          if (kind > 0) {
            if (kind === 2) throw "before";
            super(kind);
            if (kind === 1) throw "after";
          } else {
            const peek = () => this;
            if (kind < 0) peek();
            super("zero");
            console.log(peek() === this);
          }
          console.log("done");
        }
      }
      for (const kind of [0, 1, 2, 3, -1]) {
        try { new Derived(kind); } catch (e) { console.log(typeof e === "string" ? e : "no receiver"); }
      }
    `,
  },
  {
    name: "a derived constructor's defaults create functions",
    source: `
      class Base { constructor(value) { this.value = value(); } }
      class Derived extends Base {
        constructor(a, read = () => a, own = function () { return this.tag; }, { nested = () => read } = {}) {
          super(read);
          this.tag = "t";
          this.own = own;
          a = 9;
          this.after = nested()();
        }
      }
      const made = new Derived(4);
      console.log(made.value, made.after, made.own());
      console.log(new Derived(1, () => 2).value);
    `,
  },
  {
    name: "default derived constructors forward arguments and the final instance prototype",
    source: `
      class Base {
        field = 4;
        constructor(a, b) { this.value = a + b; }
        read() { return this.value + this.field; }
        static label() { return this.name; }
      }
      class Middle extends Base {}
      class Leaf extends Middle { readLeaf() { return this.read(); } }
      const leaf = new Leaf(2, 3);
      console.log(leaf.readLeaf(), leaf.constructor === Leaf, Leaf.length, Leaf.label());
      console.log(Object.getPrototypeOf(Leaf) === Middle,
        Object.getPrototypeOf(Leaf.prototype) === Middle.prototype,
        Object.getPrototypeOf(leaf) === Leaf.prototype);
      try { Leaf(); } catch (e) { console.log("class call rejected"); }
      try { new leaf.readLeaf(); } catch (e) { console.log("method new rejected"); }
    `,
  },
  {
    name: "default derived construction consults the current superclass without changing the instance prototype",
    source: `
      class Base { constructor(x) { this.value = x; } }
      class Alternate { constructor(x) { this.value = x + 10; } }
      class Derived extends Base {}
      Object.setPrototypeOf(Derived, Alternate);
      const value = new Derived(3);
      console.log(value.value, Object.getPrototypeOf(value) === Derived.prototype,
        Object.getPrototypeOf(Derived.prototype) === Base.prototype);
      Object.setPrototypeOf(Derived, {});
      try { new Derived(); } catch (e) { console.log("nonconstructor rejected"); }
    `,
  },
  {
    name: "default derived construction preserves base object returns and thrown completions",
    source: `
      class Base { constructor(x) { if (x < 0) throw x; if (x) return { replacement: x }; return 9; } }
      class Derived extends Base {}
      console.log(new Derived(2).replacement, Object.getPrototypeOf(new Derived(0)) === Derived.prototype);
      try { new Derived(-1); } catch (e) { console.log(e); }
    `,
  },
  {
    name: "default derived construction initializes each class's own fields after its superclass",
    source: `
      let key = "items";
      const seed = 5;
      class Base {
        constructor(value) {
          this.value = value;
          this.before = this.items;
        }
        set ready(value) { throw value; }
      }
      class Middle extends Base {
        [key] = [this.value, seed];
        ready = this.items[0] + this.items[1];
      }
      key = "renamed";
      class Leaf extends Middle { total = this.ready + 1; }
      const first = new Leaf(2);
      const second = new Leaf(3);
      console.log(first.before === undefined, first.items !== second.items, first.total, second.total,
        "renamed" in first, Object.getPrototypeOf(first) === Leaf.prototype);
    `,
    end: "normal",
  },
  {
    name: "derived fields initialize on a replacement object but skip a throwing superclass",
    source: `
      let runs = 0;
      const replacement = {};
      class Base {
        constructor(value) { if (value < 0) throw value; return replacement; }
      }
      class Derived extends Base { marker = ++runs; }
      try { new Derived(-1); } catch (error) { console.log(error, runs, "marker" in replacement); }
      const instance = new Derived(1);
      console.log(instance === replacement, instance.marker, runs);
    `,
    end: "normal",
  },
  {
    name: "null heritage and null superclass prototype have distinct construction behavior",
    source: `
      class Empty extends null {}
      console.log(Object.getPrototypeOf(Empty.prototype), Empty.length);
      try { new Empty(); } catch (e) { console.log("null base rejected"); }
      function Base() { this.value = 7; }
      Base.prototype = null;
      class Derived extends Base {}
      console.log(Object.getPrototypeOf(Derived.prototype), new Derived().value,
        Object.getPrototypeOf(new Derived()) === Derived.prototype);
    `,
  },
  {
    name: "heritage evaluation reads the prototype once and rejects invalid superclass values",
    source: `
      let count = 0;
      function choose() { count++; return Base; }
      function Base() {}
      Base.prototype = { value: 4 };
      class Derived extends choose() {}
      Base.prototype = { value: 9 };
      console.log(count, new Derived().value);
      Base.prototype = 1;
      try { const Bad = class extends Base {}; } catch (e) { console.log("bad prototype"); }
      try { const Bad = class extends 1 {}; } catch (e) { console.log("bad base"); }
      const arrow = () => 1;
      Object.defineProperty(arrow, "prototype", { get() { count++; return {}; } });
      try { const Bad = class extends arrow {}; } catch (e) { console.log("arrow rejected", count); }
    `,
  },
  {
    name: "derived class name is uninitialized in heritage and captured by methods",
    source: `
      class Base {}
      const Derived = class Inner extends Base { self() { return Inner; } };
      console.log(new Derived().self() === Derived);
      try { const Invalid = class Inner extends Inner {}; } catch (e) { console.log("self TDZ"); }
      let Later;
      try { const Invalid = class extends Later {}; } catch (e) { console.log("undefined base"); }
    `,
  },
  {
    name: "a borrowed super call saves the getter result before an argument changes the home prototype",
    source: `
      const first = {
        get method() {
          console.log("first getter", this.seed);
          return function (v) { return this.seed + v; };
        },
      };
      const second = {
        get method() {
          console.log("second getter", this.seed);
          return function (v) { return this.seed * v; };
        },
      };
      const home = {
        seed: 100,
        run() {
          return super[(Object.setPrototypeOf(home, second), "method")](
            (Object.setPrototypeOf(home, first), 3)
          );
        },
        again() { return super.method(3); },
      };
      Object.setPrototypeOf(home, first);
      const borrower = { seed: 7, run: home.run, again: home.again };
      console.log(borrower.run(), borrower.again());
    `,
  },
  {
    name: "a computed super assignment sees the prototype installed by the key",
    source: `
      let keys = 0;
      const first = {
        get x() { throw "stale getter"; },
        set x(value) { throw "stale setter"; },
      };
      const second = {
        get x() { console.log("get", this.seed); return this.seed + 10; },
        set x(value) { console.log("set", this.seed); this.seen = value; },
      };
      const home = {
        run() {
          return super[(keys++, Object.setPrototypeOf(home, second), "x")] += 5;
        },
      };
      Object.setPrototypeOf(home, first);
      const borrower = { seed: 7, x: 99, run: home.run };
      console.log(borrower.run(), keys, borrower.x, borrower.seen, home.seen, second.seen);
    `,
  },
  {
    name: "super assignment calls an inherited setter with the subclass receiver",
    source: `
      class Base {
        set value(v) { this.stored = v; }
        static set total(v) { this.seen = v; }
      }
      class Derived extends Base {
        write(v) { super.value = v; return this; }
        writeArrow(v) { return ((x) => { super["value"] = x; return this; })(v); }
        static write(v) { super.total = v; }
      }
      const d = new Derived().write(3);
      console.log(d.stored, Base.prototype.stored, new Derived().writeArrow(4).stored);
      Derived.write(5);
      console.log(Derived.seen, Base.seen);
    `,
  },
  {
    name: "super assignment creates or updates a data property on the receiver, not the parent",
    source: `
      class Base {}
      Base.prototype.count = 1;
      class Derived extends Base {
        bump() { super.count = 5; return this.count; }
        keep() { this.own = 1; super.own = 2; return this.own; }
        static mark() { super.tag = "derived"; }
      }
      const d = new Derived();
      console.log(d.bump(), Base.prototype.count, new Derived().count, d.keep());
      Derived.mark();
      console.log(Derived.tag, Base.tag);
      Object.defineProperty(Derived.prototype, "hidden", { value: 1, writable: true, enumerable: false });
      class Leaf extends Derived { write() { super.hidden = 7; return this.hidden; } }
      console.log(new Leaf().write(), Derived.prototype.hidden);
    `,
  },
  ...["fixed", "computed", "receiverFixed", "receiverAccessor"].map((method) => ({
    name: `super assignment rejects ${method} with TypeError`,
    end: "throw",
    source: `
      class Base { get computed() { return 1; } }
      Object.defineProperty(Base.prototype, "fixed", { value: 1 });
      class Derived extends Base {
        fixed() { super.fixed = 2; }
        computed() { super.computed = 2; }
        receiverFixed() { Object.defineProperty(this, "own", { value: 1 }); super.own = 2; }
        receiverAccessor() {
          Object.defineProperty(this, "own", { get() { return 1; }, set(v) { this.other = v; } });
          super.own = 2;
        }
      }
      try { new Derived()["${method}"](); }
      finally { console.log(Base.prototype.fixed, "${method}"); }
    `,
  })),
  {
    name: "compound and update super assignment read through the parent and write to the receiver",
    source: `
      let reads = 0;
      class Base {
        get score() { reads++; return this.bonus ?? 10; }
        set score(v) { this.saved = v; }
      }
      Base.prototype.count = 1;
      Base.prototype.label = null;
      const key = "count";
      class Derived extends Base {
        run() {
          super.count += 1;
          const old = super[key]++;
          super.label ??= "set";
          super.label ||= "unused";
          this.bonus = 3;
          super.score *= 2;
          console.log(old, this.count, Base.prototype.count, this.label, this.saved, reads);
        }
      }
      new Derived().run();
    `,
  },
];

const heritageSplit = {
  entry: "entry.mjs",
  modules: { "prefix.mjs": ["#0", "#1", "#3", "#4"], "entry.mjs": ["#2", "#5"] },
};

export const inheritanceSplitCases = [
  {
    name: "reassigning the superclass breaks the heritage prefix",
    source: `
      var Base = class { value() { return 1; } };
      Base = class { value() { return 2; } };
      var Earlier = class extends Base {};
      var Pivot = class extends Base {};
      var config = { factor: 3 };
      var local = [5];
      console.log(new Earlier().value(), new Pivot().value(), config.factor, local[0]);
    `,
    spec: {
      entry: "entry.mjs",
      modules: { "prefix.mjs": ["#0", "#1", "#2", "#4", "#5"], "entry.mjs": ["#3", "#6"] },
    },
    uncertifiedHeritage: true,
  },
  {
    name: "a function superclass lacks the recognized class origin",
    source: `
      var Base = function (value) { this.value = value; };
      var Earlier = class extends Base {};
      var Pivot = class extends Base {};
      var config = { factor: 3 };
      var local = [5];
      console.log(new Earlier(7).value, new Pivot(11).value, config.factor, local[0]);
    `,
    spec: heritageSplit,
    uncertifiedHeritage: true,
  },
  {
    name: "a declaration cannot read the subclass before its initialization",
    source: `
      var Base = class {};
      var Earlier = class extends Base {};
      var Pivot = class extends Base {};
      var saved = Pivot;
      var local = [5];
      console.log(Object.getPrototypeOf(Earlier) === Base, saved === Pivot, local[0]);
    `,
    spec: heritageSplit,
    refused: true,
  },
  {
    name: "heritage checks replay after another subclass and across local allocations",
    source: `
      var Base = class {
        constructor(value) { this.value = value; }
        get amount() { return this.value; }
      };
      var Earlier = class extends Base { read() { return this.amount + 1; } };
      var Pivot = class extends Base { read() { return this.amount * 2; } };
      var config = { factor: 3 };
      var local = [5];
      console.log(new Earlier(7).read(), new Pivot(11).read(), config.factor, local[0],
        Object.getPrototypeOf(Pivot) === Base, Object.getPrototypeOf(Pivot.prototype) === Base.prototype);
    `,
    spec: heritageSplit,
    certifiedHeritage: { pivot: 2, crossed: [3, 4] },
  },
];

// Each coefficient · 2^exponent is an exact binary64 rounding boundary. Use
// integer arithmetic so neither decimal neighbor rounds before the test runs.
function roundingBoundaryStrings() {
  const midpoints = [
    [1n, -1075], // zero and the least subnormal
    [3n, -1075], // adjacent subnormals, with the upper significand even
    [(1n << 53n) - 1n, -1075], // largest subnormal and least normal
    [(1n << 53n) + 1n, -53], // just above 1, with the lower significand even
    [(1n << 53n) + 3n, -53], // just above 1, with the upper significand even
    [(1n << 54n) - 1n, -53], // rounding carries into the next exponent at 2
    [(1n << 54n) - 1n, 970], // overflow threshold
  ];
  return midpoints.flatMap(([coefficient, exponent]) => {
    const places = Math.max(0, -exponent);
    const digits = exponent < 0 ? coefficient * 5n ** BigInt(places) : coefficient << BigInt(exponent);
    return [-1n, 0n, 1n].flatMap((offset) => {
      const decimal = `${digits * 10n + offset}e-${places + 1}`;
      return [decimal, `-${decimal}`];
    });
  });
}

// Node 22 exposes nodejs.dispose rather than the standard well-known symbol.
function disposeBoundary(region) {
  if (Symbol.dispose?.description === "Symbol.dispose") return {};
  return {
    end: "unknown",
    expectedStop: { region, detail: "unsupported host reference %Symbol%.dispose", left: 0, out: ["before"] },
  };
}

export const cases = [
  {
    name: "module object rest binds selected properties before it copies the others",
    source: `
      const get = (name, value) => { console.log("read", name); return value; };
      const source = {
        __proto__: { inherited: 1 },
        get kept() { return get("kept", 1); },
        get second() { return get("second", undefined); },
        get first() { return get("first", 2); },
      };
      Object.defineProperty(source, "hidden", { value: 3 });
      const { first, second = get("default", 4), ...others } = source;
      console.log(first, second, others.kept, others.first, others.hidden, others.inherited);
      let { "kept": renamed, ...lexical } = source, { ...all } = { x: 5, y: 6 };
      lexical = 7;
      console.log(renamed, lexical, all.x, all.y);
    `,
  },
  {
    name: "a module object rest of undefined throws after its initializer",
    source: `
      const empty = () => { console.log("initializer"); };
      const { ...rest } = empty();
      console.log("unreachable");
    `,
  },
  {
    name: "a module object rest leaves its names in their dead zone until it is bound",
    source: `
      const early = () => rest;
      try { early(); } catch (e) { console.log("dead zone"); }
      const { a = (() => { try { return early(); } catch (e) { return "still dead"; } })(), ...rest } = { b: 1 };
      console.log(a, early().b);
    `,
  },
  {
    name: "private field updates preserve numeric results, brand and receiver effects",
    source: `
      let reads = 0;
      function receiver(value) { reads++; return value; }
      class Worker {
        #working = "2";
        get working() { return this.#working; }
        begin() { return this.#working++; }
        finish() { return --this.#working; }
        update(value) { return receiver(value).#working++; }
      }
      const worker = new Worker();
      console.log(worker.begin(), worker.working, worker.finish());
      console.log(worker.update(worker), worker.working, reads);
      try { worker.update({}); }
      catch { console.log("brand rejected", worker.working, reads); }
    `,
    end: "normal",
  },
  {
    name: "private accessors, static private elements and brand checks",
    source: `
      let log = "";
      class Gauge {
        static #made = 0;
        static #first = Gauge.#bump();
        #celsius = 0;
        get #fahrenheit() { return this.#celsius * 9 / 5 + 32; }
        set #fahrenheit(value) { this.#celsius = (value - 32) * 5 / 9; }
        get #label() { return "gauge"; }
        set #only(value) { log += " " + value; }
        static #bump() { return ++Gauge.#made; }
        static get #count() { return Gauge.#made; }
        constructor(f) { Gauge.#bump(); this.#fahrenheit = f; }
        read() { return this.#label + " " + this.#celsius + " " + this.#fahrenheit; }
        bump() { this.#fahrenheit += 18; this.#only = this.#celsius; return this.#celsius; }
        relabel() { this.#label = "other"; }
        peek() { return this.#only; }
        #cache = null;
        cached() { return (this.#cache ??= this.#celsius) + " " + (this.#label ||= "other"); }
        static count() { return Gauge.#count + " " + Gauge.#first; }
        static owns(o) { return #fahrenheit in o; }
        static ownsStatic(o) { return #made in o; }
        static celsius(o) { return o.#celsius; }
        static { log += (#made in Gauge) + " " + (#celsius in Gauge) + " " + Gauge.#count; }
      }
      const gauge = new Gauge(212);
      console.log(gauge.read(), gauge.bump(), Gauge.count(), log);
      console.log(Gauge.owns(gauge), Gauge.owns({}), Gauge.ownsStatic(Gauge), Gauge.ownsStatic(gauge));
      try { gauge.relabel(); } catch { console.log("no setter"); }
      try { gauge.peek(); } catch { console.log("no getter"); }
      try { Gauge.owns(1); } catch { console.log("primitive"); }
      try { Gauge.celsius({}); } catch { console.log("foreign"); }
      class Sub extends Gauge {}
      console.log(Sub.count(), Gauge.ownsStatic(Sub), gauge.cached());
    `,
    end: "normal",
  },
  {
    name: "each evaluation of a class body has its own private brands",
    source: `
      function make() {
        return class {
          #brand = 1;
          #m() { return this.#brand; }
          static owns(o) { return #brand in o; }
          static call(o) { return o.#m(); }
        };
      }
      const A = make();
      const B = make();
      console.log(A.owns(new A()), A.owns(new B()), B.owns(new B()), A.call(new A()));
      try { A.call(new B()); } catch { console.log("other brand"); }
    `,
    end: "normal",
  },
  {
    name: "super in private methods and accessors uses the prototype or the class as home object",
    source: `
      class Base {
        greet() { return "base"; }
        static make() { return "made"; }
        get v() { return this.stored ?? 0; }
        set v(x) { this.stored = x * 2; }
      }
      class Child extends Base {
        #greet() { return super.greet() + "!"; }
        get #tag() { return super.greet().length; }
        set #tag(x) { super.v = x; }
        static #make() { return super.make() + "?"; }
        static get #kind() { return super.make().length; }
        static #count = Child.#make();
        run() { this.#tag = 3; return this.#greet() + " " + this.#tag + " " + this.v + " " + this.stored; }
        static run() { return Child.#make() + " " + Child.#kind + " " + Child.#count; }
        static same(a, b) { return a.#greet === b.#greet; }
      }
      const first = new Child();
      console.log(first.run(), Child.run(), Child.same(first, new Child()));
      Base.prototype.greet = function () { return "patched"; };
      console.log(first.run());
    `,
    end: "normal",
  },
  {
    name: "static private elements run in source order after static private methods and accessors are installed",
    source: `
      let log = "";
      function note(x) { log += x + ";"; return x; }
      class Base { static base() { return "B"; } }
      class A extends Base {
        static a = note("a " + A.#m() + " " + A.#acc);
        static #p = note("p " + (#q in A) + " " + (#m in A));
        static { note("block " + A.#p + " " + (#q in A) + " " + (this.a !== undefined)); }
        static #q = note("q " + (this === A) + " " + super.base());
        static b = note("b " + A.#q);
        static #m() { return "M" + super.base() + (this === A); }
        static get #acc() { return "G" + (this === A); }
        static set #acc(v) { note("set " + v + " " + (this === A)); }
        static { A.#acc = "x"; note("last " + A.#acc); }
      }
      console.log(log);
      console.log(A.a, A.b, "a" in A, "" in A);
    `,
    end: "normal",
  },
  {
    name: "a throwing static private initializer leaves earlier elements installed and later ones absent",
    source: `
      let log = "";
      let Escaped;
      try {
        class T {
          static #before = (log += "before;", 1);
          static #m() { return "m"; }
          static get #g() { return "g"; }
          static { Escaped = T; log += "block;"; }
          static #boom = (() => { throw "boom"; })();
          static after = (log += "after;", 2);
          static #later = 3;
          static has(o) { return (#before in o) + " " + (#m in o) + " " + (#g in o) + " " + (#boom in o) + " " + (#later in o); }
        }
      } catch (e) { log += "caught " + e; }
      console.log(log, Escaped.has(Escaped), Escaped.after);
    `,
    end: "normal",
  },
  {
    name: "a subclass does not carry its parent's static private brand",
    source: `
      class P {
        static #s = 1;
        static #m() { return 2; }
        static has(o) { return (#s in o) + " " + (#m in o); }
        static read(o) { return o.#s; }
        static call(o) { return o.#m(); }
      }
      class Q extends P {}
      console.log(P.has(P), P.has(Q), Q.has(Q), Q.read(P), Q.call(P));
      try { P.read(Q); } catch { console.log("no static field on the subclass"); }
      try { P.call(Q); } catch { console.log("no static method on the subclass"); }
    `,
    end: "normal",
  },
  {
    name: "each evaluation of a class body has its own static private brands",
    source: `
      function make(tag) {
        return class {
          static #id = tag;
          static #m() { return tag; }
          static id(o) { return o.#id + o.#m(); }
          static has(o) { return #id in o; }
        };
      }
      const X = make("x");
      const Y = make("y");
      console.log(X.id(X), Y.id(Y), X.has(X), X.has(Y), Y.has(X));
      try { X.id(Y); } catch { console.log("foreign static brand"); }
    `,
    end: "normal",
  },
  {
    name: "optional call of a lexical task skips arguments only for a nullish task",
    source: `
      let reads = 0;
      function run(task) { return task?.(++reads); }
      console.log(run(undefined), run(null), reads);
      console.log(run(function (x) { return this === undefined && x === 1; }), reads);
      try { run(0); } catch { console.log("not callable", reads); }
      const sentinel = {};
      try { run(() => { throw sentinel; }); }
      catch (error) { console.log(error === sentinel, reads); }
    `,
    end: "normal",
  },
  {
    name: "RegExp slots survive prototype changes while flags observes overridden properties",
    source: `
      const rx = /ab/dgimsy;
      const proto = Object.getPrototypeOf(rx);
      console.log(rx.source, rx.flags, rx.hasIndices, rx.unicode, rx.unicodeSets, rx.lastIndex);
      console.log(proto === Object.getPrototypeOf(/z/u), proto.source, proto.flags, proto.global);
      Object.defineProperty(rx, "global", { get() { this.visits = 1; return false; } });
      Object.defineProperty(rx, "ignoreCase", { get() { this.visits += 1; return true; } });
      console.log(rx.flags, rx.visits);
      try { delete rx.lastIndex; } catch (e) { console.log("nonconfigurable"); }
      const plain = Object.create(proto);
      try { console.log(plain.source); } catch (e) { console.log("brand check"); }
      Object.setPrototypeOf(rx, null);
      console.log(rx.source, rx.lastIndex);
      Object.setPrototypeOf(rx, proto);
      console.log(rx.source);
    `,
  },
  {
    name: "object spread snapshots own keys, then checks each descriptor before reading",
    end: "normal",
    source: `
      const source = {
        __proto__: { inherited: 1 },
        get 10() { console.log("ten"); return this.marker; },
        get 2() {
          console.log("two");
          delete this.gone;
          this.added = 1;
          Object.defineProperty(this, "hidden", { enumerable: false });
          return 2;
        },
        gone: 3, hidden: 4, marker: 5,
      };
      Object.defineProperty(source, "__proto__", { value: 6, enumerable: true });
      const target = { set marker(v) { throw "setter called"; }, ...source, 10: 9 };
      console.log(target[2], target[10], target.marker, target.__proto__, Object.getPrototypeOf(target) === Object.getPrototypeOf({}));
      console.log("inherited" in target, "gone" in target, "added" in target, "hidden" in target);
      target.marker = 7;
      console.log(source.marker, target.marker, delete target.marker);
    `,
  },
  {
    name: "object spread evaluates operands once and stops on a throwing getter",
    end: "normal",
    source: `
      const source = { get value() { console.log("getter"); throw "stop"; } };
      function operand() { console.log("operand"); return source; }
      try { const result = { first: console.log("before"), ...operand(), last: console.log("after") }; }
      catch (e) { console.log(e); }
      const mixed = { ...null, ...false, ...42, ...undefined, ..."éø", ...["x"] };
      console.log(mixed[0], mixed[1], "length" in mixed);
    `,
  },
  {
    name: "var destructuring evaluates its RHS once and writes earlier targets before a getter throws",
    end: "normal",
    source: `let calls = 0;
      function rhs() { calls++; return { first: 4, get second() { console.log(a); throw 3; } }; }
      try { var { first: a, second: b } = rhs(); } catch (e) { console.log(calls, a, b, e); }
      try { var { x } = null; } catch (e) { console.log("null rejected", x); }`,
  },
  {
    name: "array assignment observes writes to the source and evaluates targets after exhaustion",
    end: "normal",
    source: `
      const values = [1, 2];
      const box = {};
      let keys = 0;
      function key() { keys++; values[1] = 7; return "v"; }
      const result = ([, box[key()], box.end, box[key() + "2"]] = values);
      console.log(result === values, keys, box.v, box.end, box.v2);
    `,
  },
  {
    name: "array assignment evaluates each target before the iterator step that fills it",
    end: "normal",
    source: `
      let i = 0;
      const items = {
        get [Symbol.iterator]() {
          console.log("get iterator");
          return function () {
            console.log("open", this === items);
            return {
              get next() {
                console.log("get next");
                return () => {
                  console.log("step", i);
                  return { get done() { console.log("done?"); return i >= 3; }, get value() { console.log("value"); return i++; } };
                };
              },
              get return() { console.log("get return"); return function (...args) { console.log("close", args.length); return {}; }; },
            };
          };
        },
      };
      const holder = { set a(v) { console.log("set a", v); }, set b(v) { console.log("set b", v); } };
      const base = (tag) => (console.log("base", tag), holder);
      const key = (tag) => (console.log("key", tag), tag);
      let local;
      console.log(([base("a")[key("a")], , local, base("b")[key("b")]] = (console.log("rhs"), items)) === items, local);
      i = 0;
      console.log(([local] = items) === items, local);
      console.log(([] = items) === items);
    `,
  },
  {
    name: "array assignment closes the iterator after a target throws, not after the iterator throws",
    end: "normal",
    source: `
      const iterable = (events) => ({
        [Symbol.iterator]() {
          return {
            next() {
              if (events.next) throw "next threw";
              if (events.primitive) return 1;
              return {
                get done() { if (events.done) throw "done threw"; return events.finished; },
                get value() { if (events.value) throw "value threw"; return 7; },
              };
            },
            get return() {
              console.log("return read");
              if (events.absent) return null;
              return () => { if (events.close) throw "close threw"; return events.closed ? 1 : {}; };
            },
          };
        },
      });
      const holder = { x: 0, set bad(v) { throw "set " + v; } };
      const target = () => { throw "target threw"; };
      const attempt = (name, run) => {
        try { run(); console.log(name, "ended"); }
        catch (e) { console.log(name, typeof e === "string" ? e : "engine error"); }
      };
      attempt("next", () => { [holder.x] = iterable({ next: true }); });
      attempt("primitive result", () => { [holder.x] = iterable({ primitive: true }); });
      attempt("done", () => { [holder.x] = iterable({ done: true }); });
      attempt("value", () => { [holder.x] = iterable({ value: true }); });
      attempt("hole skips value", () => { [,] = iterable({ value: true }); });
      attempt("setter", () => { [holder.x, holder.bad] = iterable({}); });
      attempt("setter over close", () => { [holder.bad] = iterable({ close: true }); });
      attempt("setter after the end", () => { [holder.x, holder.bad] = iterable({ finished: true }); });
      attempt("target", () => { [target().x] = iterable({ closed: true }); });
      attempt("constant", () => { const fixed = 1; [fixed] = iterable({}); });
      attempt("close", () => { [holder.x] = iterable({ close: true }); });
      attempt("primitive close", () => { [holder.x] = iterable({ closed: true }); });
      attempt("no close", () => { [holder.x] = iterable({ absent: true }); });
      attempt("undefined", () => { [holder.x] = undefined; });
      attempt("not iterable", () => { [holder.x] = {}; });
      console.log(holder.x);
    `,
  },
  {
    name: "array assignment in a derived constructor writes members of the new instance",
    end: "normal",
    source: `
      const pair = (first, second) => ({
        [Symbol.iterator]() {
          let i = 0;
          return { next() { i++; return { done: i > 2, value: i === 1 ? first : second }; } };
        },
      });
      class Cell { constructor(value) { this.value = value; } }
      class Base { constructor(first) { this.first = first; } }
      class Derived extends Base {
        constructor(on) {
          super(new Cell(0));
          this.second = new Cell(0);
          on && (this.start = 1, [this.first.value, this.second.value] = this.pair(), this.end = 2);
        }
        pair() { return pair(this.start, this.start + 1); }
      }
      const on = new Derived(true), off = new Derived(false);
      console.log(on.first.value, on.second.value, on.end, off.first.value, off.end);
    `,
  },
  {
    name: "getter on a prototype three levels up sees the receiver",
    source: `
      const base = { get who() { return this.name; }, name: "base" };
      const middle = Object.create(base);
      const upper = Object.create(middle);
      const leaf = Object.create(upper);
      leaf.name = "leaf";
      console.log(leaf.who, upper.who, Object.getPrototypeOf(Object.getPrototypeOf(leaf)) === middle);
    `,
  },
  {
    name: "setter on a prototype runs with the receiver and can throw",
    source: `
      const base = { set v(x) { this.seen = x; if (x > 1) throw "too big"; } };
      const o = Object.create(base);
      o.v = 1;
      console.log(o.seen, "v" in o, Object.getPrototypeOf(o) === base);
      try { o.v = 2; } catch (e) { console.log("caught", e, o.seen); }
      o.v = 3;
    `,
  },
  {
    name: "finally overrides a return and a throw",
    source: `
      function a() { try { return "try"; } finally { return "finally"; } }
      function b() { try { throw "thrown"; } finally { return "swallowed"; } }
      function c() { for (let i = 0; i < 3; i++) { try { return i; } finally { if (i < 2) continue; } } return "end"; }
      function d() { let log = ""; try { try { throw 1; } finally { log += "inner "; } } catch (e) { log += "outer " + e; } return log; }
      console.log(a(), b(), c(), d());
    `,
  },
  {
    name: "delete of a missing, an own and a fixed property",
    source: `
      const o = { a: 1 };
      console.log(delete o.missing, delete o.a, o.a, "a" in o);
      Object.defineProperty(o, "fixed", { value: 1 });
      try { delete o.fixed; } catch (e) { console.log("cannot delete", o.fixed); }
      const child = Object.create({ inherited: 1 });
      console.log(delete child.inherited, child.inherited);
    `,
  },
  {
    name: "a method called with a different this",
    source: `
      const a = { name: "a", who() { return this.name; }, arrow: () => typeof this };
      const b = { name: "b", who: a.who };
      const free = a.who;
      console.log(a.who(), b.who(), a.arrow(), (0, a.who) === free);
      try { free(); } catch (e) { console.log("no this"); }
      function Maker() { this.made = true; }
      console.log(new Maker().made, typeof Maker.prototype, Maker.prototype.constructor === Maker);
    `,
  },
  {
    name: "closures capture a loop variable per turn",
    source: `
      const lets = {}; const vars = {};
      for (let i = 0; i < 3; i++) lets[i] = () => i;
      for (var j = 0; j < 3; j++) vars[j] = () => j;
      console.log(lets[0](), lets[1](), lets[2](), vars[0](), vars[2]());
      const steps = {};
      for (let k = 0; k < 2; k++) { steps[k] = () => k; k += 0; }
      let n = 0;
      for (let m = 0; m < 3; m++) { const read = () => m; m++; n += read(); }
      console.log(steps[0](), steps[1](), n);
    `,
  },
  {
    name: "var is hoisted out of a block, function declarations are made on entry",
    source: `
      console.log(typeof early, hoisted, later());
      { var hoisted = 1; }
      if (hoisted) { var early = 2; }
      function later() { return typeof inner + " " + deep; function inner() {} if (false) { var deep; } }
      console.log(early, hoisted);
    `,
  },
  {
    name: "switch saves the discriminant and skips later labels after a match",
    end: "normal",
    source: `
      function query(value) { console.log("discriminant", value); return value; }
      function test(label) { console.log("label", label); return label; }
      function run(value, stop) {
        let scoped = "outside";
        switch (query(value)) {
          case test(0):
          case test(1):
            { let scoped = "inside"; console.log(scoped); }
            var captured = scoped;
            if (stop) break;
          case test(2):
            console.log("two", captured);
          default:
            console.log("default");
        }
        console.log("after", scoped, captured);
      }
      run(1, false);
      run(0, true);
      run(2, false);
      run(4, false);
    `,
  },
  {
    name: "switch fallthrough propagates return, throw and outer continue",
    end: "normal",
    source: `
      const token = {};
      function run(mode) {
        let n = 0;
        for (let i = 0; i < 2; i++) {
          switch (i) {
            case 0:
              n += 1;
              if (mode === 0) return n;
              if (mode === 1) throw token;
            default:
              n += 10;
              continue;
          }
        }
        return n;
      }
      console.log(run(0), run(2));
      try { run(1); } catch (e) { console.log(e === token); }
    `,
  },
  {
    name: "a read in the temporal dead zone throws",
    source: `
      console.log("before");
      { try { tdz; } catch (e) { console.log("caught in block"); } let tdz = 1; console.log(tdz); }
      const f = () => late;
      f();
      let late = 1;
    `,
  },
  {
    name: "typeof a name in the dead zone throws, of an undeclared name does not",
    source: `
      console.log(typeof nowhere, typeof undefined, typeof null, typeof (() => 1), typeof {}, typeof "", typeof 1, typeof true);
      typeof soon;
      const soon = 1;
    `,
  },
  {
    // `linkedRefusals` in `differential.mjs` has the refusal.
    name: "an assignment to an undeclared name",
    source: `try { missing = 1; } catch (e) { console.log("assignment"); }`,
  },
  {
    // Lowering cannot tell an undeclared name from a global of the host, and a world cannot throw from a read.
    name: "a read of an undeclared name is unknown code",
    source: `console.log("before"); try { missing; } catch (e) { console.log("read"); }`,
    end: "unknown",
    expectedStop: { region: 2, detail: "unsupported host reference missing", left: 0, out: ["before"] },
  },
  {
    name: "assignment to a constant and to a function's own name",
    source: `
      const c = 1;
      try { c = 2; } catch (e) { console.log("const", c); }
      const f = function self() { try { self = 1; } catch (e) { return typeof self; } };
      console.log(f(), f.name, f.length, (function (a, b) {}).length, (() => {}).name);
      c++;
    `,
  },
  {
    name: "defineProperty: data and accessor descriptors, and what a fixed property refuses",
    source: `
      const o = {};
      Object.defineProperty(o, "ro", { value: 1 });
      try { o.ro = 2; } catch (e) { console.log("read only", o.ro); }
      Object.defineProperty(o, "ro", { value: 1 });
      try { Object.defineProperty(o, "ro", { value: 2 }); } catch (e) { console.log("fixed"); }
      try { Object.defineProperty(o, "ro", { get() { return 3; } }); } catch (e) { console.log("no accessor"); }
      let hidden = 5;
      Object.defineProperty(o, "acc", { get() { return hidden; }, set(v) { hidden = v * 2; }, configurable: true });
      o.acc = 4;
      console.log(o.acc, hidden);
      Object.defineProperty(o, "acc", { value: "data now" });
      console.log(o.acc);
      Object.defineProperty(o, "getOnly", { get: () => 1 });
      try { o.getOnly = 2; } catch (e) { console.log("no setter"); }
      try { Object.defineProperty(o, "bad", { get() {}, value: 1 }); } catch (e) { console.log("both"); }
      try { Object.defineProperty(1, "x", {}); } catch (e) { console.log("not an object"); }
      const desc = { get value() { console.log("reads value"); return 7; }, writable: 1 };
      console.log(Object.defineProperty(o, "viaGetter", desc) === o, o.viaGetter);
      o.viaGetter = 8;
      console.log(o.viaGetter, Object.defineProperty(o, "nan", { value: NaN }) === Object.defineProperty(o, "nan", { value: NaN }));
      try { Object.defineProperty(o, "zero", { value: 0 }); Object.defineProperty(o, "zero", { value: -0 }); } catch (e) { console.log("zeros differ"); }
    `,
  },
  {
    name: "a getter on Object.prototype is found from every object",
    source: `
      const top = Object.getPrototypeOf({});
      console.log(Object.getPrototypeOf(top), Object.getPrototypeOf(() => 1) === Object.getPrototypeOf(function () {}));
      Object.defineProperty(top, "inherited", { get() { return typeof this; }, configurable: true });
      const f = () => 1;
      console.log({}.inherited, f.inherited, Object.create(null).inherited, {}.other);
      delete top.inherited;
      console.log({}.inherited);
    `,
  },
  {
    name: "Object.create with a null prototype refuses unmodeled property descriptors",
    source: `console.log("before"); console.log(Object.create(null, { x: { value: 7 } }).x);`,
    end: "unknown",
    expectedStop: { region: 2, detail: "Object.create with properties", left: 0, out: ["before"] },
  },
  {
    name: "setPrototypeOf: a new chain, a cycle, a primitive",
    source: `
      const a = { from: "a" }; const b = { from: "b" }; const o = Object.create(a);
      console.log(o.from, Object.setPrototypeOf(o, b) === o, o.from, Object.setPrototypeOf(1, null));
      try { Object.setPrototypeOf(b, o); } catch (e) { console.log("cycle"); }
      Object.setPrototypeOf(o, null);
      console.log(o.from, Object.getPrototypeOf(o));
      try { Object.setPrototypeOf(o, 1); } catch (e) { console.log("not an object"); }
      try { Object.create(1); } catch (e) { console.log("not a prototype"); }
      Object.getPrototypeOf(undefined);
    `,
  },
  {
    name: "object literals: __proto__, accessors, shorthand, computed and numeric keys",
    source: `
      const proto = { inherited: 1 }; const k = "computed"; const short = 2;
      const o = { __proto__: proto, short, [k + 1]: 3, 1: "one", 1.5: "half", get acc() { return 4; }, set acc(v) {}, m() { return 5; } };
      const nulled = { __proto__: null }; const ignored = { __proto__: 7 }; const own = { ["__proto__"]: 8 };
      console.log(o.inherited, o.short, o.computed1, o[1], o["1.5"], o.acc, o.m(), o.m.name, Object.getPrototypeOf(nulled));
      console.log(Object.getPrototypeOf(ignored) === Object.getPrototypeOf({}), own.__proto__ === 8, o[0.5 + 1]);
      const dup = { a: 1, get a() { return 2; }, b: 3, b: 4 };
      console.log(dup.a, dup.b);
    `,
  },
  {
    name: "calls: what is not a function, new, and the order of evaluation",
    source: `
      let log = "";
      const note = (x) => { log += x; return x; };
      try { (note("f"), undefined)(note("a")); } catch (e) { log += "!"; }
      try { ({}).nope(note("b")); } catch (e) { log += "!"; }
      try { null[note("k")]; } catch (e) { log += "!"; }
      try { null.x = note("r"); } catch (e) { log += "!"; }
      try { new (() => 1)(); } catch (e) { log += "!"; }
      try { new ({ m() {} }).m(); } catch (e) { log += "!"; }
      function Returns() { this.a = 1; return { b: 2 }; }
      function Ignores() { this.a = 1; return 3; }
      console.log(log, new Returns().b, new Ignores().a);
    `,
  },
  {
    name: "classes: methods, accessors, fields and statics, and the names they give",
    source: `
      let order = "";
      class A {
        own = (order += "field ", 1);
        static count = (order += "static ", 0);
        static make(v) { A.count++; return new A(v); }
        constructor(v) { order += "ctor "; this.v = v; }
        get twice() { return this.v * 2; }
        set twice(x) { this.v = x / 2; }
        describe() { return this.own + ":" + this.v; }
        arrow = () => this.v;
      }
      const a = A.make(4);
      a.twice = 10;
      const arrow = a.arrow;
      console.log(order, a.describe(), a.twice, arrow(), A.count, A.name, A.length, typeof A, a.constructor === A);
      console.log(Object.getPrototypeOf(a) === A.prototype, "describe" in a, delete a.own, a.own);
      const B = class { static who = this.name; };
      const C = class Named { static self = Named; };
      console.log(B.who, C.self === C, C.name, (class {}).name);
      try { A(); } catch (e) { console.log("needs new"); }
      try { new Early(); } catch (e) { console.log("dead zone"); }
      class Early {}
      A.prototype = 1;
    `,
  },
  {
    name: "array push is an opaque host value",
    source: `const a = []; console.log(a.length); console.log(typeof a.push);`,
    end: "unknown",
    expectedStop: { region: 3, detail: "host value %Array.prototype.push% is inspected", left: 0, out: ["0"] },
  },
  {
    name: "arrays: literals, indices, length",
    source: `
      const a = [1, "two", [3]];
      console.log(a[0], a[1], a[2][0], a.length, a[3], a["1"], 1 in a, 5 in a, typeof a);
      console.log(delete a[0], a[0], a.length, Object.getPrototypeOf(a) === Object.getPrototypeOf([]));
    `,
  },
  {
    name: "numbers print as Node prints them",
    source: `
      console.log(0.1 + 0.2, 1 / 3, 1e21, 1e-7, 123456789012345680000, 5e-324, 1.7976931348623157e308, -0, 0, NaN, -Infinity);
      console.log(String(-0), "" + -0, 100, 1e5, 0.000001, 1.5e-10, 9007199254740992, 9007199254740994, 4.35, 0.1 * 3, 9007199254740993);
      console.log(5 % 3, -5 % 3, 5 % -3, 5.5 % 2, -0 % 1, 1 % 0, 1e300 % 7, 0.5 % 0.1, -1e-320 % 3e-321);
      console.log(7 >> 1, -7 >> 1, -7 >>> 28, 1 << 31, 1 << 32, ~5, 5 & 3, 5 | 3, 5 ^ 3, 4294967301 | 0, -1 >>> 0, 1e21 | 0);
    `,
  },
  {
    name: "conversions between primitives",
    source: `
      console.log("3" * "4", "0x10" - 0, " 12 " - 0, "1e3" - 0, "" - 0, "abc" - 0, ".5" - 0, "5." - 0, "-Infinity" - 0, "1_0" - 0);
      console.log(1 + "2", "2" + 1, 1 + true, null + 1, undefined + 1, "a" + null, "a" + undefined, true + "x", +"  ", -"");
      console.log(1 == "1", 0 == "", null == undefined, null == 0, "1" == true, NaN == NaN, "a" === "a", 0 === -0, 1 != "1");
      console.log("a" < "b", "a" < "B", "10" < "9", 10 < "9", "x" < 1, null <= 0, undefined <= 0, "abc" >= "ab", 2 > "1");
      console.log(!"", !"0", !0, !NaN, !null, !{}, !-0, void 0, typeof void 0, "abc".length, "abc"[1], "é".length);
      console.log(null ?? "n", undefined ?? "u", 0 ?? "z", 0 || "o", 1 && "a", "" && "never", String(null), \`\${1}-\${true}-\${null}\`);
    `,
  },
  {
    name: "exponentiation gives the values the specification fixes and exact integer powers",
    end: "normal",
    source: `
      console.log(2 ** 10, (-2) ** 3, 2 ** -0, NaN ** 0, 1 ** Infinity, (-1) ** -Infinity, (-8) ** 0.5);
      console.log(0 ** -1, (-0) ** -3, (-0) ** 3, (-0) ** 2, Infinity ** -2, (-Infinity) ** 3, 0.5 ** Infinity);
      let x = 3;
      x **= 2;
      console.log(x, 3 ** 33);
    `,
  },
  {
    name: "BigInt arithmetic, comparison and mixing",
    end: "normal",
    source: `
      console.log(10n ** 20n, 7n / 2n, -7n / 2n, -7n % 2n, 5n & -3n, -5n | 2n, 5n ^ -1n, 1n << 70n, -9n >> 2n, -(3n), ~5n);
      console.log(1n < 2, 2n > 1.5, 1n == 1, 1n == "1", 0n == "", 2n < "3", 3n < "x", 1n + "x", typeof 1n, 0n ? 1 : 2);
      let b = 5n;
      b++;
      console.log(b, b--, b, -b);
      let mixed = "no";
      try {
        1n + 1;
      } catch (e) {
        mixed = "yes";
      }
      let zero = "no";
      try {
        1n / 0n;
      } catch (e) {
        zero = "yes";
      }
      console.log(mixed, zero);
    `,
  },
  {
    name: "String converts a symbol to its descriptive string",
    source: `
      let caught = "no";
      try {
        console.log(String(Symbol.iterator), String(Symbol.toPrimitive), String(1), String(null));
      } catch (e) {
        caught = "yes";
      }
      console.log(caught);
    `,
  },
  {
    name: "string subtraction rounds at binary64 boundaries",
    end: "normal",
    source: `
      const inputs = ${JSON.stringify(roundingBoundaryStrings())};
      for (let i = 0; i < inputs.length; i++) {
        const rounded = inputs[i] - 0;
        console.log(rounded, 1 / rounded);
      }
    `,
  },
  {
    name: "assignment operators evaluate the target once",
    source: `
      let reads = 0;
      const o = { n: 1 };
      const pick = () => { reads++; return o; };
      pick().n += 2; pick().n++; --pick().n; pick().n *= 2; pick().n ||= 5; pick().n &&= 6; pick().missing ??= 7;
      let x = 5;
      const before = x++ + x; const after = --x - x--;
      console.log(o.n, o.missing, reads, x, before, after, (x += 2, x *= 3), x %= 4, x <<= 2, x ^= 1);
      let s = "a"; s += 1; s += null;
      let u; u ??= "set"; u ??= "kept"; let z = 0; z ||= "or"; z &&= "and";
      console.log(s, u, z);
    `,
  },
  {
    name: "a thrown primitive ends the program with its value",
    source: `
      console.log("printed");
      throw 1.5;
    `,
  },
  {
    name: "a thrown object ends the program",
    source: `
      try { throw { code: 1 }; } catch (e) { console.log(e.code); }
      const f = () => { throw f; };
      f();
    `,
  },
  {
    name: "break and continue leave through finally",
    source: `
      let log = "";
      for (let i = 0; i < 4; i++) {
        try { if (i === 1) continue; if (i === 3) break; log += i; } finally { log += "f"; }
      }
      let w = 0;
      while (true) { if (++w > 2) break; }
      console.log(log, w);
    `,
  },
  {
    name: "a post-test cursor advances before checking the next character",
    end: "normal",
    source: `
      // Acorn's lookahead advances by the width of the current code point.
      // The initial code point can be a backslash (not an identifier letter).
      const points = [92, 97, 0x10400, 0, 33];
      let next = 0, point = points[next];
      do { next += point <= 0xffff ? 1 : 2; }
      while ((point = points[next]) === 97 || point === 0x10400);
      // A pre-test rewrite sees the backslash first and skips every advance.
      let before = 0, initial = points[before];
      while (initial === 97 || initial === 0x10400) {
        before += initial <= 0xffff ? 1 : 2;
        initial = points[before];
      }
      console.log(next, point, before, initial);
    `,
  },
  {
    name: "post-test loop control and abrupt completion preserve effects",
    end: "throw",
    source: `
      let trace = "", turns = 0;
      do {
        trace += "body";
        try {
          if (++turns === 1) continue;
          break;
        } finally { trace += "finally"; }
      } while ((trace += "test", true));
      function finish() {
        do { return "return"; } while ((trace += "wrong", true));
      }
      try {
        do { throw "body throw"; } while ((trace += "wrong", true));
      } catch (error) { trace += error; }
      function fail() { trace += "condition throw"; throw "stop"; }
      console.log(trace, finish());
      try { do { trace += "last body"; } while (fail()); }
      finally { console.log(trace); }
    `,
  },
  {
    name: "a call of a host function the world does not answer for is unknown code",
    source: `console.log("before"); const r = JSON.stringify(4); console.log("after", r);`,
    allowHost: true,
    end: "unknown",
    expectedStop: { region: 2, detail: "unsupported host reference %JSON%.stringify", left: 0, out: ["before"] },
  },
  {
    // The specification fixes the base before the right-hand side; V8 reads it again on the write.
    name: "a right-hand side that changes the super base stops the model",
    source: `
      class Base { set value(v) { this.base = v; } }
      class Other { set value(v) { this.other = v; } }
      class Derived extends Base {
        write() {
          super.value = (Object.setPrototypeOf(Derived.prototype, Other.prototype), 1);
          return [this.base, this.other].join(",");
        }
      }
      console.log("before");
      console.log(new Derived().write());
    `,
    end: "unknown",
    expectedStop: { region: 5, detail: "the right-hand side changed the super base", left: 0, out: ["before"] },
  },
  {
    name: "indirect eval stops replay after evaluating its argument",
    source: `
      console.log("before");
      const value = (0, eval)("1 + " + Number(-0));
      console.log("after", Math.abs(value));
    `,
    end: "unknown",
    expectedStop: { region: 2, detail: "host function %eval% is called", left: 1, out: ["before"] },
  },
  {
    // Module code is strict, so `eval` declares nothing outside its own code.
    name: "a direct eval leaves module bindings resolved",
    source: `
      const value = 1;
      const evaluate = (code) => eval(code);
      console.log(typeof value, typeof evaluate, value);
    `,
    end: "normal",
  },
  {
    name: "the world: methods of a string",
    source: `
      const s = "  Hello, World  ";
      const t = s.trim();
      console.log(t.toUpperCase(), t.toLowerCase(), t.slice(1, -1), t.slice(-5), t.substring(7), t.at(-1));
      console.log(t.indexOf("o"), t.lastIndexOf("o"), t.includes("World"), t.startsWith("Hell"), t.endsWith("x"));
      console.log(t.charAt(1), t.charCodeAt(1), t.codePointAt(0), t.padStart(15, "*"), t.padEnd(15, "-") + "|");
      console.log("ab".repeat(3), "a-b-c".replace("-", "+"), "a-b-c".replaceAll("-", "+"), "abc".concat(1, null, true));
      console.log("b".localeCompare("a"), "x".search("x"), "\u00e9".normalize("NFD").length, t.length, t[0], t[99]);
    `,
  },
  {
    name: "only two-string replace on a string skips the world",
    source: `
      const s = "a1a";
      console.log(s.replace(1, "x"), s.replace("a", "$&!"), s.replace("a", 7));
      console.log(s.replace("a"), s.replace("a", "x", "extra"));
      const replace = s.replace;
      try { replace("a", "x"); } catch { console.log("missing receiver"); }
      async function resume() {
        const text = await s;
        console.log(text.replace("a", "x"), text.replaceAll("a", "x"));
      }
      resume();
    `,
    end: "normal",
  },
  {
    name: "String.codePointAt combines pairs and preserves lone surrogates",
    source: `
      const pair = String.fromCharCode(0xd83d, 0xde00);
      const isolated = String.fromCharCode(0xd83d, 65, 0xdc00);
      console.log(pair.codePointAt(0), pair.codePointAt(1), pair.codePointAt(2));
      console.log(isolated.codePointAt(0), isolated.codePointAt(1), isolated.codePointAt(2));
      console.log("a".codePointAt(-0.5), "a".codePointAt(1));
    `,
  },
  {
    name: "String.codePointAt keeps object index coercion unknown",
    source: `
      console.log("before");
      "a".codePointAt({ valueOf() { return 0; } });
    `,
    end: "unknown",
    expectedStop: {
      region: 2,
      detail: "host function %String.prototype.codePointAt% is called",
      left: 0,
      out: ["before"],
    },
  },
  {
    name: "the world: numbers, Math and the parsing functions",
    source: `
      const n = 1234.5678;
      console.log(n.toFixed(2), n.toString(16), n.toString(2).length, n.toPrecision(3), n.toExponential(1), (255).toString(36));
      console.log(Math.abs(-3), Math.max(1, "5", 3), Math.min(), Math.floor(-1.5), Math.round(2.5), Math.sign(-0), Math.hypot(3, 4));
      console.log(Math.imul(65537, 65537), Math.clz32(1), Math.trunc(-7.9), Math.sqrt(2), Math.pow(2, 0.5), Math.atan2(1, 1));
      console.log(parseInt("42px", 10), parseInt("ff", 16), parseFloat("3.5e2x"), isNaN("x"), isFinite("12"), Number("0x10"), Number(""));
      console.log(Number.isInteger(5.0), Number.isSafeInteger(2 ** 3), Number.isNaN(NaN), Number.parseFloat("1.5"), Boolean(""), Boolean("0"));
      console.log(String.fromCharCode(72, 105), String.fromCodePoint(955), true.toString(), (false).valueOf(), (5).valueOf());
      const r = Math.random();
      console.log(r >= 0, r < 1, Math.random() === r);
    `.replace("2 ** 3", "8"),
  },
  {
    name: "Number and the global bindings share each parser but the two parsers are distinct",
    source: `
      if (Number.parseInt !== parseInt || Number.parseFloat !== parseFloat || parseInt === parseFloat) throw 1;
      console.log(Number.parseInt("ff", 16), parseInt("7"), Number.parseFloat("4.5"), parseFloat("3.7"));
    `,
    end: "normal",
  },
  {
    name: "the world: a host function throws, caught and not",
    source: `
      try { "x".repeat(-1); } catch (e) { console.log("repeat caught"); }
      try { (1).toFixed(101); } catch (e) { console.log("toFixed caught"); }
      try { "x".normalize("bad"); } catch (e) { console.log("normalize caught"); }
      try { String.fromCodePoint(-1); } catch (e) { console.log("fromCodePoint caught"); }
      const slice = "abc".slice;
      try { slice(1); } catch (e) { console.log("no receiver"); }
      console.log("before");
      (1).toString(99);
    `,
    end: "throw",
  },
  {
    name: "the world: calls in a chain, each on the result of the one before",
    source: `
      console.log("abc".toString(), (12).toString(), true.toString());
      console.log("a".concat("b").concat("c").length, "abc".slice(1).slice(1), "  x ".trim().padStart(3, "0"));
    `,
  },
  {
    name: "a method of a string called on an object hands the host an object",
    source: `const o = { upper: "x".toUpperCase }; console.log("before"); o.upper();`,
    end: "unknown",
    expectedStop: {
      region: 3,
      detail: "host function %String.prototype.toUpperCase% is called",
      left: 0,
      out: ["before"],
    },
  },
  {
    name: "a property a string does not have is looked up on Object.prototype",
    source: `
      const top = Object.getPrototypeOf({});
      console.log("abc".missing, (5).missing, true.missing, "abc"[7], "abc"["01"]);
      top.missing = "found";
      Object.defineProperty(top, "shout", { get() { return typeof this + ":" + this; }, configurable: true });
      console.log("abc".missing, (5).missing, true.missing, "abc".shout, (5).shout, false.shout);
      top[7] = "seven";
      console.log("abc"[7], "abc"[1], "abc".length, "".length);
      delete top.missing;
      delete top.shout;
      delete top[7];
    `,
  },
  {
    name: "the iterator symbol is a distinct inherited method key",
    source: `
      class Box {
        value = 7;
        [Symbol.iterator]() { return this.value; }
        "Symbol.iterator"() { return "string"; }
      }
      const box = new Box();
      const sym = Symbol.iterator;
      const record = { ...{ [sym]: 3, "Symbol.iterator": 5 }, [Symbol.iterator]() { return this["Symbol.iterator"]; } };
      console.log(typeof sym, Symbol.iterator === sym, sym === "Symbol.iterator", sym in []);
      console.log(sym in box, box[sym](), box[sym].name, box["Symbol.iterator"]());
      console.log(record[sym](), record[sym].name, record["Symbol.iterator"]);
      box[sym] = 8;
      console.log(box[sym], box["Symbol.iterator"](), delete box[sym], box[sym]());
      function local() {
        const Symbol = { iterator: "plain" };
        return ({ [Symbol.iterator]: 4 }).plain;
      }
      console.log(local());
    `,
    end: "normal",
  },
  {
    name: "fresh symbol brands with the same description have independent instance fields",
    source: `
      const brand = Symbol("brand");
      const other = Symbol("brand");
      let field = brand;
      class Box {
        [field] = true;
        [other] = false;
        "brand" = "string";
      }
      field = other;
      const a = new Box();
      const b = new Box();
      a[brand] = 42;
      console.log(typeof brand, brand === other, brand === "brand", Symbol() === Symbol());
      console.log(brand in a, other in a, Symbol("brand") in a, Symbol.iterator in a);
      console.log(a[brand], a[other], a.brand, b[brand]);
      console.log(delete a[other], other in a, other in b);
      function local() {
        const Symbol = (description) => description;
        return Symbol("shadowed");
      }
      console.log(local());
    `,
    end: "normal",
  },
  {
    name: "a thrown fresh symbol is reported as a symbol",
    source: `throw Symbol("brand");`,
    end: "throw",
  },
  {
    name: "a native host call with a fresh symbol stops at the boundary",
    source: `console.log("before"); Boolean(Symbol());`,
    end: "unknown",
    expectedStop: { region: 2, detail: "a fresh symbol crosses the opaque host boundary", left: 0, out: ["before"] },
  },
  {
    name: "a thrown iterator symbol stays distinct from a string",
    source: `throw Symbol.iterator;`,
    end: "throw",
  },
  {
    name: "a thrown Symbol.match keeps its well-known identity",
    source: `throw Symbol.match;`,
    end: "throw",
  },
  {
    name: "a fresh symbol with the same description as Symbol.match stays distinct",
    source: `throw Symbol("Symbol.match");`,
    end: "throw",
  },
  {
    name: "a native host call with an iterator symbol argument stops at the boundary",
    source: `console.log("before"); Boolean(Symbol.iterator);`,
    end: "unknown",
    expectedStop: { region: 2, detail: "Symbol.iterator crosses the opaque host boundary", left: 0, out: ["before"] },
  },
  {
    name: "the intrinsic Symbol supplies each modeled well-known symbol, read directly or through an alias",
    source: `
      const S = Symbol;
      console.log(typeof S.toPrimitive, S.toPrimitive === Symbol.toPrimitive, S.hasInstance === Symbol.hasInstance);
      console.log(S.asyncIterator === S.iterator, S["toStringTag"] === Symbol.toStringTag);
      const record = { [Symbol.toPrimitive]: 1, [S.asyncIterator]: 2, [Symbol.toStringTag]: 3 };
      console.log(record[S.toPrimitive], record[Symbol.asyncIterator], record[S.toStringTag]);
      console.log(Symbol.asyncIterator in record, "Symbol.asyncIterator" in record, S.iterator in record);
    `,
    end: "normal",
  },
  {
    // A realm with explicit resource management has the well-known symbols; Node 22 has its own
    // `nodejs.dispose` symbols instead, and the model stops at the read.
    name: "explicit resource management's symbols come from the host",
    ...disposeBoundary(3),
    source: `
      console.log("before");
      const S = Symbol;
      console.log(typeof S.dispose, S.dispose === Symbol.dispose, S.asyncDispose === S.dispose);
      const record = { [S.dispose]: 1, [Symbol.asyncDispose]: 2 };
      console.log(record[Symbol.dispose], record[S.asyncDispose], Symbol.dispose in record, "Symbol.dispose" in record);
      throw Symbol["dispose"];
    `,
  },
  {
    name: "Symbol.for returns one registered symbol per string key, and Symbol.keyFor reads it back",
    source: `
      const S = Symbol;
      const a = Symbol.for("app.key");
      const b = S.for("app" + ".key");
      console.log(typeof a, a === b, a === Symbol("app.key"), a === Symbol.for("other"), a === Symbol.iterator);
      console.log(Symbol.for(12) === Symbol.for("12"), Symbol.for() === Symbol.for("undefined"), Symbol.for(null) === S.for("null"));
      console.log(Symbol.keyFor(a), S.keyFor(Symbol.for("")), Symbol.keyFor(Symbol("app.key")), Symbol.keyFor(Symbol.iterator));
      const record = { [a]: 1 };
      console.log(record[b], b in record, "app.key" in record, Symbol.for("other") in record);
    `,
    end: "normal",
  },
  {
    name: "Symbol.for of a symbol key throws ToString's TypeError",
    source: `console.log("before"); Symbol.for(Symbol.for("key"));`,
    end: "throw",
  },
  {
    name: "Symbol.keyFor of a string throws a TypeError",
    source: `console.log("before"); Symbol.keyFor("key");`,
    end: "throw",
  },
  {
    // ToString of an object calls its `toString`, which the model does not run.
    name: "Symbol.for of an object key is unknown code",
    source: `console.log("before"); Symbol.for({ toString() { return "key"; } });`,
    end: "unknown",
    expectedStop: { region: 2, detail: "an object is converted to a primitive", left: 0, out: ["before"] },
  },
  {
    name: "an unmodeled member of the intrinsic Symbol is unknown code",
    source: `console.log("before"); const species = Symbol.species; console.log(typeof species);`,
    end: "unknown",
    expectedStop: { region: 2, detail: "a property of host value %Symbol%", left: 0, out: ["before"] },
  },
  {
    name: "symbol-keyed class methods, getters and generators",
    source: `
      class Bag {
        constructor(...items) { this.items = items; }
        [Symbol.iterator]() {
          let i = 0;
          const items = this.items;
          return { next: () => (i < items.length ? { value: items[i++], done: false } : { value: undefined, done: true }) };
        }
        [Symbol.asyncIterator]() { return "async"; }
        get [Symbol.toStringTag]() { return "Bag"; }
        [Symbol.toPrimitive]() { return this.items.length; }
        static [Symbol.hasInstance](value) { return value === "bag"; }
      }
      const bag = new Bag(1, 2, 3);
      let total = 0;
      for (const item of bag) total += item;
      console.log(total, Bag.prototype[Symbol.iterator].name, bag[Symbol.toStringTag], bag[Symbol.toPrimitive]());
      console.log("bag" instanceof Bag, bag instanceof Bag, Symbol.iterator in Bag.prototype);
      console.log(Bag[Symbol.hasInstance].name, Bag.prototype[Symbol.toPrimitive].name);
      console.log(bag[Symbol.asyncIterator](), Bag.prototype[Symbol.asyncIterator].name);
      class Lines { *[Symbol.iterator]() { yield "line"; } }
      const generator = Lines.prototype[Symbol.iterator];
      console.log(generator.name, typeof generator, Object.getPrototypeOf(generator) === Object.getPrototypeOf(function* () {}));
    `,
    end: "normal",
  },
  {
    name: "a generator call binds plain parameters and suspends at the start; resuming it stops",
    source: `
      let calls = 0;
      function* g(a, b) { calls++; yield a; }
      g.prototype.tag = "mine";
      const it = g(1, 2);
      console.log(typeof it, calls, Object.getPrototypeOf(it) === g.prototype, it.tag);
      console.log("before next");
      it.next();
      console.log("after next");
    `,
    end: "unknown",
    expectedStop: {
      region: 7,
      detail: "resuming a generator requires suspension semantics",
      left: 0,
      out: ["object 0 true mine", "before next"],
    },
  },
  {
    name: "generator methods make distinct suspended generators and are not constructors",
    source: `
      function* g(x) {}
      try { new g(); } catch (e) { console.log("not a constructor"); }
      const o = { *m(y) { yield y; } };
      const a = o.m(1), b = o.m(2);
      console.log(a !== b, Object.getPrototypeOf(a) === o.m.prototype);
      console.log(Object.getPrototypeOf(o.m.prototype) === Object.getPrototypeOf(g.prototype));
      class C { static *s(z) {} }
      console.log(Object.getPrototypeOf(C.s(0)) === C.s.prototype);
    `,
    end: "normal",
  },
  {
    name: "a generator whose parameter default runs code stops at the call",
    source: `
      let seen = 0;
      function* d(x = seen++) { yield x; }
      console.log("before");
      d();
      console.log(seen);
    `,
    end: "unknown",
    expectedStop: {
      region: 4,
      detail: "deferred function d: generator parameter binding runs code",
      left: 0,
      out: ["before"],
    },
  },
  {
    // Node 22 has its own `nodejs.dispose` symbols; the model stops at their reads there.
    name: "dispose symbols key class methods",
    ...disposeBoundary(2),
    source: `
      console.log("before");
      class Stream {
        [Symbol.dispose]() { return "dispose"; }
        static [Symbol.asyncDispose]() { return "static"; }
      }
      const stream = new Stream();
      console.log(stream[Symbol.dispose](), Stream[Symbol.asyncDispose](), Stream.prototype[Symbol.dispose].name);
      console.log(Symbol.dispose in Stream.prototype, Symbol.asyncDispose in Stream.prototype);
    `,
  },
  {
    name: "static computed fields take their keys at definition and their values afterwards, in order",
    source: `
      let trace = "";
      const key = (name) => { trace += "k" + name + ","; return name; };
      const value = (name) => { trace += "v" + name + ","; return name.toUpperCase(); };
      class Table {
        static [key("a")] = value("a");
        [key("m")]() { return "method"; }
        static [key("b")] = value("b");
        [key("i")] = value("i");
        static [Symbol.toStringTag] = value("tag");
        static [key(1)] = Table.a + Table.b;
      }
      console.log(trace);
      console.log(Table.a, Table.b, Table[1], Table[Symbol.toStringTag], new Table().m(), Table.prototype.m.name);
      console.log(trace);
    `,
    end: "normal",
  },
  {
    name: "a throwing computed key stops the class before later keys and every initializer",
    source: `
      let trace = "";
      const key = (name) => { trace += name; if (name === "b") throw "bad key"; return name; };
      try {
        class Broken { static [key("a")] = (trace += "A"); static [key("b")] = (trace += "B"); [key("c")]() {} }
      } catch (e) {
        console.log(e, trace);
      }
    `,
    end: "normal",
  },
  {
    // ToPropertyKey calls the object's toString. The model has no ToPrimitive for
    // objects and stops before the call.
    name: "a computed class key that ToPropertyKey converts by calling toString",
    source: `
      console.log("before");
      const key = { toString() { console.log("toString"); return "named"; } };
      class Keyed { static [key] = 1; }
      console.log(Keyed.named);
    `,
    end: "unknown",
    expectedStop: { region: 3, detail: "an object is converted to a primitive", left: 0, out: ["before"] },
  },
  {
    name: "the host is handed an object",
    source: `console.log("abc".slice(1)); console.log("abc".replace("b", () => "x"));`,
    end: "unknown",
    expectedStop: { region: 2, detail: "host function %String.prototype.replace% is called", left: 0, out: ["bc"] },
  },
  {
    name: "host recordings preserve supplementary receivers, arguments and results",
    source: `
      const s = String.fromCodePoint(0x10000);
      console.log(s, s.isWellFormed(), "x".concat(s), "a𐀀".indexOf(s), "a𐀀b".slice(1, 3));
      console.log(s === "𐀀", s.charCodeAt(0), s.charCodeAt(1), s.codePointAt(0));
    `,
    end: "normal",
  },
  {
    name: "a supplementary string from the host can be thrown",
    source: `throw String.fromCodePoint(0x10000);`,
    end: "throw",
  },
  {
    name: "host recordings preserve isolated surrogates in receivers, arguments and results",
    source: `
      const s = String.fromCharCode(0xd800);
      const t = s.concat("x", s);
      console.log(s.length, t.length, t.charCodeAt(2), t[0] === s, s < String.fromCharCode(0xdc00), t.toWellFormed());
    `,
    end: "normal",
  },
  {
    name: "console.log of an isolated surrogate is left to the host",
    source: `console.log("before"); console.log(String.fromCharCode(0xdc00));`,
    end: "unknown",
    expectedStop: { region: 2, detail: "console.log writes an isolated UTF-16 surrogate", left: 0, out: ["before"] },
  },
  {
    name: "a member of a host global the world does not answer for",
    source: `console.log(Math.abs(-1)); console.log(Math.E);`,
    end: "unknown",
    expectedStop: { region: 2, detail: "unsupported host reference %Math%.E", left: 0, out: ["1"] },
  },
  {
    name: "a host function is a value: stored, passed, called later",
    source: `
      const fns = { abs: Math.abs, parse: parseInt };
      const apply = (f, x) => f(x);
      console.log(apply(fns.abs, -2), apply(fns.parse, "7.9"), apply(Number, "3"), [Math.max][0](1, 2));
    `,
  },
  {
    name: "the Math intrinsic retains its type when stored and passed",
    source: `const o = { m: Math }; const same = (x) => x; console.log(typeof same(o.m));`,
    end: "normal",
  },
  {
    name: "a native static method keeps its function type after a property lookup and local call",
    source: `const o = { f: Math.abs }; const same = (x) => x; const f = same(o.f); console.log("stored"); console.log(typeof f);`,
    end: "normal",
  },
  {
    name: "Object.prototype.hasOwnProperty sees own properties only",
    source: `
      const o = Object.create({ inherited: 1 });
      o.own = 2;
      console.log(o.hasOwnProperty("own"), o.hasOwnProperty("inherited"), ({}).hasOwnProperty("a"));
    `,
    end: "normal",
  },
  {
    name: "object addition converts an object through valueOf",
    source: `console.log("before"); const o = { valueOf() { return 1; } }; console.log(o + 1);`,
    end: "normal",
  },
  {
    name: "object addition stops when valueOf reads an unanswered host property",
    source: `console.log("before"); const o = { valueOf() { return Math.E; } }; console.log(o + 1);`,
    end: "unknown",
    expectedStop: { region: 3, detail: "unsupported host reference %Math%.E", left: 0, out: ["before"] },
  },
  {
    name: "console.log of an object is the host's formatting",
    source: `console.log("before"); console.log({});`,
    end: "unknown",
    expectedStop: { region: 2, detail: "console.log writes an object", left: 0, out: ["before"] },
  },
  {
    name: "a caught engine error is opaque",
    source: `try { null.x; } catch (e) { console.log(typeof e); console.log(e.message); }`,
    end: "unknown",
    expectedStop: { region: 1, detail: "a property of an engine error", left: 0, out: ["object"] },
  },
  {
    name: "a sparse index write grows length and leaves intermediate properties absent",
    source: `const a = [1]; a[3] = 9; console.log(a.length, 1 in a, 2 in a, a[3]);
      a[1] = undefined; console.log(a.length, 1 in a, 2 in a);`,
    end: "normal",
  },
  {
    // Node's recording includes what its jobs print later, and the model ends with them pending, so the
    // continuations print nothing.
    name: "an async function runs to its first await and returns its pending promise",
    source: `
      async function first(x) {
        console.log("start", x);
        const y = await x;
        return y;
      }
      async function inner() { return 4; }
      async function second() {
        let v = 1;
        await inner();
        v = 2;
      }
      const p = first(3);
      const q = second();
      console.log("caller", typeof p, p !== q);
    `,
    end: "normal",
  },
  {
    name: "a return before the first await settles the promise synchronously",
    source: `
      async function early(flag) {
        if (flag) return "early";
        await 0;
      }
      const p = early(true);
      const q = early(false);
      console.log(typeof p, p !== q);
    `,
    end: "normal",
  },
  {
    name: "await reads then synchronously before suspending",
    source: `
      async function run() {
        console.log("before");
        await { get then() { console.log("then read"); } };
      }
      run();
    `,
    end: "normal",
  },
];

// Run the resumed continuations against Node, including FIFO stops.
export const suspendCases = [
  {
    name: "a stop in the first resumed job leaves the next continuation queued",
    source: `
      let live = "before";
      async function first() {
        await 0;
        console.log("resumed", live);
        const other = (async () => 3)();
        other.constructor = {};
        await other;
      }
      async function second() {
        await 1;
        console.log("later", live);
      }
      first();
      second();
      live = "after";
    `,
    end: "unknown",
    expectedStop: {
      region: 0,
      pendingJobs: 1,
      detail: "await requires an intrinsic Promise constructor",
      left: 0,
      out: ["resumed after"],
    },
  },
  {
    name: "await expressions inside larger expressions resume in order",
    source: `
      async function add(a) {
        console.log("in", a);
        const b = (await a) + (await 2);
        console.log("sum", b);
        return b;
      }
      async function main() {
        const r = await add(1);
        console.log("result", r);
      }
      main();
      console.log("sync end");
    `,
    end: "normal",
  },
  {
    name: "a rejection resumes into the catch and finally frames of the awaiting function",
    source: `
      async function fail() {
        await 0;
        throw "boom";
      }
      async function run() {
        try {
          await fail();
          console.log("not reached");
        } catch (e) {
          console.log("caught", e);
        } finally {
          console.log("finally");
        }
        return "done";
      }
      async function main() { console.log(await run()); }
      main();
      console.log("first");
    `,
    end: "normal",
  },
  {
    name: "await inside a loop keeps the loop's frames",
    source: `
      async function count() {
        let s = 0;
        for (let i = 0; i < 3; i++) {
          s += await i;
          console.log("step", i, s);
        }
        return s;
      }
      async function main() { console.log("total", await count()); }
      main();
      console.log("start");
    `,
    end: "normal",
  },
  {
    name: "two async functions interleave through the job queue",
    source: `
      async function a() { console.log("a1"); await null; console.log("a2"); await null; console.log("a3"); }
      async function b() { console.log("b1"); await null; console.log("b2"); }
      a();
      b();
      console.log("sync");
    `,
    end: "normal",
  },
  {
    name: "await statements write their targets when they resume",
    source: `
      async function targets(p) {
        const c = await p;
        let l = await (c + 1);
        var v = await (l + 1);
        let assigned = 0;
        assigned = await (v + 1);
        await console.log("discarded");
        console.log(c, l, v, assigned);
      }
      targets(1);
      console.log("caller");
    `,
    end: "normal",
  },
  {
    name: "an async arrow with an expression body awaits",
    source: `
      const double = async (x) => (await x) * 2;
      async function main() { console.log("doubled", await double(4)); }
      main();
    `,
    end: "normal",
  },
];

// Splits for `differential.mjs`: the expected outcome for each placement of the bundle `source`. `refused`: it rejects
// the split. Otherwise it accepts it, and with `differs` the split does not behave like the bundle.
export const bindingSplitCases = [
  {
    name: "certified independent assignments retain their declaration homes",
    poisonWrite: 2,
    source: `let x = 0; let y = 0; x = 1; y = 2; console.log(x, y);`,
    spec: { entry: "entry.mjs", modules: { "m0.mjs": ["#1", "#3"], "entry.mjs": ["#0", "#2", "#4"] } },
    certified: true,
  },
  {
    name: "certified sequencing copies a reference without inspecting its heap",
    source: `const object = { value: 7 }; let x = null; let y = null;
      (x = object, x); (y = object, y); console.log(x.value, y.value);`,
    spec: {
      entry: "entry.mjs",
      modules: {
        "object.mjs": ["#0"],
        "m0.mjs": ["#2", "#4"],
        "entry.mjs": ["#1", "#3", "#5"],
      },
    },
    certified: true,
  },
  {
    name: "certified binary equality copies object identities without reading the heap",
    source: `const object = {}; let x = false; let y = 0;
      x = object === object; y = 3 + 4; console.log(x, y);`,
    spec: {
      entry: "entry.mjs",
      modules: {
        "object.mjs": ["#0"],
        "m0.mjs": ["#2", "#4"],
        "entry.mjs": ["#1", "#3", "#5"],
      },
    },
    certified: true,
  },
  {
    name: "typeof remains outside the binding footprint certificate",
    source: `let x = 0; let y = 0; x = typeof x; y = 1; console.log(x, y);`,
    spec: { entry: "entry.mjs", modules: { "m0.mjs": ["#1", "#3"], "entry.mjs": ["#0", "#2", "#4"] } },
    uncertified: true,
  },
  {
    name: "a binding dependency prevents reordering assignments",
    source: `let x = 0; let y = 0; x = 1; y = x; console.log(x, y);`,
    spec: { entry: "entry.mjs", modules: { "m0.mjs": ["#1", "#3"], "entry.mjs": ["#0", "#2", "#4"] } },
    refused: true,
  },
];

export const splitCases = [
  {
    // A `throw` that the analysis reaches is unknown code, so it keeps its place after the `console.log`.
    name: "a throw does not move before an effect",
    source: `console.log("printed");\nthrow 1.5;\n`,
    spec: { entry: "entry.mjs", modules: { "entry.mjs": ["#0"], "m0.mjs": ["#1"] }, sequential: true },
    refused: true,
  },
  {
    // This order is right only for a bundle whose evaluation completes. An
    // exception that the language raises itself in pure code is not an effect to the analysis, so the read of a
    // property of `undefined` may move into a module that runs before the `console.log`. The split is accepted and
    // prints nothing. `differs`: the test expects exactly that, and that the model agrees with Node on both programs.
    name: "a TypeError of pure code moves before an effect",
    source: `const o = { a: undefined };\nconsole.log("printed");\nconst w = o.a.b;\n`,
    spec: { entry: "entry.mjs", modules: { "entry.mjs": ["#1"], "m0.mjs": ["#0", "#2"] } },
    differs: true,
  },
];
