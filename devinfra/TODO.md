# TODO

## Ducktape clone configuration implementation

- [ ] Revisit whether `devinfra/git/clone_config.sh` should be implemented in
      Python or another language as its configuration and diagnostics grow.
      Preserve the shared Nix-owned policy, activation, worktree behavior, and
      behavioral tests if changing the implementation.

## Move the remaining frontends to Vite

**Operator direction, 2026-12-23.** Keep one frontend toolchain. Agentplane bundles with
[`vite_bundle`](js/vite_bundle.bzl); everything below still uses esbuild. Convert one entry per PR
and delete it here when it lands. Also check `gaffer-private` for `spa_bundle` users.

- [ ] `props/frontend`: `esbuild_config.mjs` holds the Tailwind plugin, two aliases and `.svg` as
      text; the backend serves the bundle under `/dist/`. Vite's dev server can replace the
      hand-written `dev.mjs`.
- [ ] `finance/augur/frontend`: one unsplit `main.js` without `minify`, a separate Tailwind CLI step,
      relative asset URLs, and its own nginx image.
- [ ] `finance/plaid/{link,spend}/ui` and `airlock/frontend`: served under `/static/` and
      `/static/frontend/`, so `vite_bundle` needs Vite's `base`.
- [ ] `ai_session_archive/frontend`, `aiquota/frontend`, `devinfra/claude/session_export/frontend` and
      `study_casino/frontend`: served from `/` as a directory. Expect little beyond the BUILD change
      and dropping the `main.css` link from `index.html`.
- [ ] `attendant/viewer` and `platform_sessions/frontend`: their servers list `main.js` and `main.css`
      by name and must also serve `chunks/`. The latter's page is `status.html`, while the shared
      config expects `index.html`.
- [ ] `haku/console/frontend`: hashed names under `/_console/` come from `spa_bundle(fingerprint = True)`.
      Vite's own hashing replaces `spa_fingerprint.py`.
- [ ] Single-file IIFE bundles, called through `esbuild()` directly: the visual-test harnesses,
      Agentplane's push service worker and cache probe, `//devinfra/pr_visuals:gallery_slider_bundle`.
      They need a second macro or mode.
- [ ] Then delete `spa_bundle.bzl`, `spa_fingerprint.py`, `aspect_rules_esbuild` and the esbuild npm
      dependencies. `//devinfra/js/debundle/integration/excalidraw:bundle` uses esbuild's output as
      its test corpus; decide whether it keeps esbuild.

**Gotcha:** `vite_bundle` keeps the names `index.html`, `main.js` and `main.css`, so a server must
revalidate them. Starlette's `StaticFiles` derives its ETag from mtime and size, and Bazel normalizes
mtimes: two builds of the same size look unchanged. Agentplane hashes content instead
([`static_site.py`](../agentplane/app/frontend/serving/static_site.py)).

## `@pytest.mark.asyncio` ban

- [ ] Consider enforcing the existing `@pytest.mark.asyncio` ban (pytest-asyncio auto mode is on
      repo-wide) with a ruff rule. The owner prefers agent-instruction text over new lint code,
      so the existing `AGENTS.md` rule may suffice.

## Pydantic definition registration (schema audit C)

Decide how Study Casino should represent its WebSocket invalidation signal. Its
frontend currently consumes a supplemental schema from `study_casino/export_schema.py`.
If retained, check schema mode, nested references and name conflicts. Verify frontend
typechecking, cross-tab refresh, and malformed-frame handling.

## Generated Python import indexing (schema audit F)

Derive Gazelle import-to-target mappings from `cdk8s_import` declarations. The Python
resolver indexes literal `srcs`, and the macro sets those only during Bazel evaluation.
The cdk8s and Agentplane package trees still need explicit mappings for generated modules.
Reuse inherited directives and preserve package scope when adding new mappings.

Completion requires Gazelle to converge for all current consumers. A new binding
should need only its `cdk8s_import` declaration, with no separate consumer mapping.

## Canonicalize Bazel image pin usage

- [ ] Audit how Bazel image pins and OCI targets are represented and consumed across the repo;
      determine whether one convention can keep each target paired with its authoritative digest,
      including BuildBuddy recycling keys and other compatibility checks. Consider locally built
      images and Bazel's analysis/execution boundary. Evaluate shared key names, canonical ordering
      and compact hashes, including the cost of invalidating existing runner families.
