# Kanban debundle workload

[Cline Kanban](https://github.com/cline/kanban) (Apache-2.0) publishes its web client as a production Vite build: React,
Sentry, one entry chunk with mangled names, and one vendor chunk. The build ships source maps. Bazel downloads the npm
package pinned in [MODULE.bazel](../../../../../MODULE.bazel); nothing from it is copied here.

- [`source_layout.mjs`](source_layout.mjs) reads the source map and plans one module per application file, such as
  `index/src/components/kanban-board.mjs`. Dependency code between two application files goes to
  `index/dependencies/N.mjs`. The plan keeps the bundle's order, so no statement crosses another.
- `:equivalence_test` requires `all-outcomes` for the whole layout, with no host promise.
- `:browser_test` renders the published client and the split in Chromium without a Kanban server. Both must end on the
  same "Disconnected" screen, and the page must load every split module. It does not cover the client with a server.

To get the split itself, outside a test:

```bash
bazelisk run //devinfra/js/debundle/integration/kanban:split -- "$OUT/split" "$OUT/report.json"
```

## Updating the bundle

Change the version and hash of `kanban_npm`. The tests take the hashed chunk name from the package.
