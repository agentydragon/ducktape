# Recover minified D3 Shape

Run from the repository root with a new output directory:

```sh
p=//devinfra/js/debundle/lean/integration/library_splits
bb run "$p:operations_ladder" -- "$PWD/recovered-d3" d3-shape
```

Compare `recovered-d3/d3_shape/entry.mjs` with the modules reachable from
`recovered-d3/d3_shape/split/entry.mjs`. To repeat the CLI step on its own:

```sh
d="$PWD/recovered-d3/d3_shape"
s="$PWD/devinfra/js/debundle/lean/integration/library_splits/d3_shape"
bb run //devinfra/js/debundle/lean:operations -- --host-promise ecmascript \
  --renames=on --spec-config "$s/config.yaml" --modules-root "$s/modules" \
  --chunk main=entry.mjs "$d/entry.mjs" "$d/replay"
```

The [runner](../operations_ladder/d3_shape.mjs) bundles the full D3 Shape
1.3.7 entry and D3 Path 1.0.9 with esbuild 0.28.2. Operations receives the
unchanged 30,630-byte minified ESM and the [hand-written spec](config.yaml).
The spec orders initializers and names the declarations. For example,
[Cardinal](modules/main/curve/cardinal.yaml) uses the tension setter to
distinguish its factory from one that only falls back to the same constructor.

The split assumes [stable ECMAScript intrinsics](../../../operations/README.md#host-promises).
The [rename contract](../../../operations/README.md#renaming-bindings) allows observable
function names to change. After certified startup a separate consumer compares
the public exports, radial aliases, a basis curve, pie slices, a star and
a normalized stack in fresh realms.

## Ownership measurement

On this pin all 151 implementation units in the CLI's moves agreed with
the upstream owners from a separate source-map build of the same input.
The 52 groups comprise 51 D3 Shape files and D3 Path's implementation.
The entry retains the public export list. Paths under `main/` omit the
upstream `src/` prefix and use lowercase stems and the `.mjs` extension.
The D3 Path dependency lives in `d3_path/path.mjs`.
The spec names 132 module bindings using 38 public export pins and 79
binding patterns. Another 19 patterns claim statements. Function-local
names remain minified.

The [link selectors](modules/main/link/index.yaml) pin the three public
link factories by export name. Each pattern ends with an export list that
identifies the factory whose call to `link` supplies the private curve.
This distinguishes the horizontal and vertical curves even though their
factories have the same shape.
