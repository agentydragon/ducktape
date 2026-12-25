// Smoke tests: call a bundle's exported API (or the entry module of a split of it) and print what it computed.
//
//   node smoke.mjs <lodash|acorn|semver|zod> <path to the module>
//
// Prints one line of JSON: {"ok":true,"value":…} or {"ok":false,"error":"<ErrorName>: <first line>"}.
// A split is behaving like the bundle when both print the same line.
import assert from "node:assert/strict";
import { pathToFileURL } from "node:url";

const tests = {
  lodash: ({ chunk, groupBy }) => ({
    chunks: chunk([1, 2, 3], 2),
    groups: groupBy([1, 2, 3], (n) => n % 2),
  }),
  acorn: ({ parse }) => {
    const source = "const x = 1 + 2\nx;";
    const inserted = [];
    const program = parse(source, { ecmaVersion: 2022, onInsertedSemicolon: (pos) => inserted.push(pos) });
    assert.deepEqual(inserted, [source.indexOf("\n")]);
    assert.throws(() => parse("let x; let x;", { ecmaVersion: 2022 }), SyntaxError);
    const { id, init } = program.body[0].declarations[0];
    return [id.name, init.left.value, init.operator, init.right.value];
  },
  semver: ({ semver }) => [semver.satisfies("1.2.3", "^1.0.0"), semver.satisfies("2.0.0", "^1.0.0")],
  zod: zodSmoke,
};

export function zodSmoke({ z }) {
  const schema = z.object({ name: z.string() });
  const invalid = schema.safeParse({ name: 1 });
  // Detached methods must stay bound to their own error, even after a second error is edited.
  const { flatten } = invalid.error;
  const other = new z.ZodError([]);
  const { addIssue } = other;
  addIssue({ code: "custom", path: ["name"], message: "taken" });
  return [
    schema.parse({ name: "sample" }),
    invalid.success,
    flatten((issue) => issue.code).fieldErrors,
    other.flatten().fieldErrors,
  ];
}

export async function smoke(name, modulePath) {
  try {
    const api = await import(pathToFileURL(modulePath).href);
    return { ok: true, value: tests[name](api) };
  } catch (error) {
    return { ok: false, error: `${error?.name ?? "Error"}: ${String(error?.message ?? error).split("\n")[0]}` };
  }
}

if (import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [name, modulePath] = process.argv.slice(2);
  process.stdout.write(`${JSON.stringify(await smoke(name, modulePath))}\n`);
}
