// Compare interpreted calls to scanned generator bodies under the default premises.
// A read of Array.isArray must stay after the patch. Moving an unrelated private
// literal across the same patch must still be allowed.
export const premises = {};
const args = 'Array, "isArray", () => false';
function patch(name, body, { changes = true, generator = true } = {}) {
  return {
    name: `${name} in ${generator ? "a generator" : "an ordinary function"}`,
    source: `function${generator ? "*" : ""} act() { ${body} ${generator ? "yield 1;" : ""} }
${generator ? "act().next();" : "act();"}
const result = Array.isArray([]);
const independent = 1;
console.log(result, independent);
`,
    reorders: [
      { order: [0, 2, 1, 3, 4], behavior: changes ? "differs" : "same", stdoutDiffers: changes, accepted: !changes },
      { order: [0, 3, 1, 2, 4], behavior: "same", accepted: true },
    ],
  };
}

function both(name, body) {
  return [patch(name, body), patch(name, body, { generator: false })];
}

export const cases = [
  ...both("direct", "Array.isArray=()=>false;"),
  ...both("alias", "const a=Array; a.isArray=()=>false;"),
  ...both("computed", `const key="set"; Reflect[key](${args});`),
  ...both("descriptors", "Object.defineProperties(Array, {isArray: {value: ()=>false}});"),
  ...both("copied target", "const a=Array; const b=a; b.isArray=()=>false;"),
  ...both("copied namespace", `const R=Reflect; R.set(${args});`),
  ...both("bound method", `const set=Reflect.set.bind(Reflect); set(${args});`),
  ...both("copied method", `const set=Reflect.set; set(${args});`),
  ...both("destructured method", `const {set}=Reflect; set(${args});`),
  ...both("call forwards target", `Reflect.set.call(Reflect, ${args});`),
  ...both("Reflect.apply forwards target", `Reflect.apply(Reflect.set, Reflect, [${args}]);`),
  ...both("spread target", `Reflect.set(...[${args}]);`),
  patch("partially bound target", 'const set = Reflect.set.bind(Reflect, Array); set("isArray", () => false);'),
  patch("apply forwards renamed method", `const {set: write} = Reflect; write.apply(null, [${args}]);`),
  patch("shadowed target", "const t = {}; { const t = Array; t.isArray = () => false; }"),
  patch("cyclic copies", "let a=Array; const b=a; a=b; b.isArray=()=>false;"),
  patch("spread of aliased pack", `const pack=[${args}]; Reflect.set(...pack);`),
  patch(
    "local object is not an intrinsic",
    'const o = {}; const alias=o; Reflect.set(alias, "isArray", () => false);',
    { changes: false }
  ),
  patch("binding is not invoking", 'const set = Reflect.set.bind(null, Array, "isArray", () => false);', {
    changes: false,
  }),
  patch("nonmutating method", 'const {get} = Reflect; get(Array, "isArray");', { changes: false }),
];
