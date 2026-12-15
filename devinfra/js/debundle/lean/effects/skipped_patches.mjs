// Each generator body is scanned as skipped code. No world-hook premise.
export const premises = {};
const args = 'Array, "isArray", () => false';
function patch(name, body, changes = true) {
  return {
    name,
    source: `function* act() { ${body} yield 1; }
act().next();
const result = Array.isArray([]);
console.log(result);
`,
    reorders: [
      { order: [0, 2, 1, 3], behavior: changes ? "differs" : "same", stdoutDiffers: changes, accepted: !changes },
    ],
  };
}
export const cases = [
  patch("copied target", "const a=Array; const b=a; b.isArray=()=>false;"),
  patch("copied namespace", `const R=Reflect; R.set(${args});`),
  patch("bound method", `const set=Reflect.set.bind(Reflect); set(${args});`),
  patch("copied method", `const set=Reflect.set; set(${args});`),
  patch("destructured method", `const {set}=Reflect; set(${args});`),
  patch("call forwards target", `Reflect.set.call(Reflect, ${args});`),
  patch("Reflect.apply forwards target", `Reflect.apply(Reflect.set, Reflect, [${args}]);`),
  patch("spread target", `Reflect.set(...[${args}]);`),
  patch("partially bound target", 'const set = Reflect.set.bind(Reflect, Array); set("isArray", () => false);'),
  patch("apply forwards renamed method", `const {set: write} = Reflect; write.apply(null, [${args}]);`),
  patch("shadowed target", "const t = {}; { const t = Array; t.isArray = () => false; }"),
  patch("cyclic copies", "let a=Array; const b=a; a=b; b.isArray=()=>false;"),
  patch("spread of aliased pack", `const pack=[${args}]; Reflect.set(...pack);`),
  patch(
    "local object is not an intrinsic",
    'const o = {}; const alias=o; Reflect.set(alias, "isArray", () => false);',
    false
  ),
  patch("binding is not invoking", 'const set = Reflect.set.bind(null, Array, "isArray", () => false);', false),
  patch("nonmutating method", 'const {get} = Reflect; get(Array, "isArray");', false),
];
