# Kanban debundle workload

[Cline Kanban](https://github.com/cline/kanban) (Apache-2.0) publishes its web client as a production Vite build: React,
Sentry, one entry chunk with mangled names, and one vendor chunk. The build ships source maps. Bazel downloads the npm
package pinned in [MODULE.bazel](../../../../../MODULE.bazel); the spec quotes only the fragments its selectors need.

- [`spec/`](spec/config.yaml) puts every top-level statement of both chunks into the module of the upstream file it came
  from, under its upstream name. Each statement has a [source selector](../../docs/selectors.md).
- `:equivalence_test` requires `all_outcomes` for the whole spec, with no host promise.
- `:browser_test` renders the published client and the split in Chromium without a Kanban server. Both must end on the
  same "Disconnected" screen, and the page must load every split module. It does not cover the client with a server.

To get the split itself, outside a test:

```bash
bazelisk run //devinfra/js/debundle/integration/kanban:split -- "$OUT/split" "$OUT/report.json"
```

## Spec layout

`spec/modules/main` splits the entry chunk and `spec/modules/xterm` the vendor chunk. Module paths are upstream paths in
lower case, because the spec reader lowercases them, without the file extension:

| Path                      | Upstream                                                              |
| ------------------------- | --------------------------------------------------------------------- |
| `web-ui/src/`, `src/`     | The same directory of the Kanban repository                           |
| `vendor/<package>/`       | The file of the npm package. The scope loses its `@`                  |
| `vendor/**/*.es-import`   | The variables through which ES modules import that CommonJS module    |
| `vendor/{esbuild,rollup}` | Helpers the build tools add. `vite` and `sentry/debug-id` are similar |

Names come from the source map too, with these exceptions:

- One chunk needs distinct names. A name that several files declare gets the file as a suffix, such as
  `cn$cn` or `OVERLAY_NAME$reactAlertDialog`. Application files keep the plain name when they can.
- `Gw`, `Ou` and `jB` keep the bundle's spelling. Debundle [refuses to rename](../../cli/README.md#renaming-bindings) a
  variable to which a function assigns an anonymous function.
- xterm is published minified, so its selectors use the package's own short names, or the bundle's where those collide.

`imports:` lists the modules each file uses, in the bundle's order. An entry the file does not use is there only to keep
that order across an upstream import cycle.

## Updating the bundle

Change the version and hash of `kanban_npm`. The tests take the hashed chunk names from the package. Then repair the
selectors that no longer resolve: `--selector-batch` checks them all in seconds
([command](../../cli/README.md#try-authored-layouts-before-publishing)). The source map shows where new statements belong.
