# Props Frontend

React + Mantine dashboard for Props evaluation results.

```bash
cd props && docker compose up -d postgres registry
bazelisk run //props/frontend:dev       # frontend :5173 + backend :8000, with watch
```

## Running evaluations

Open **Runs** and select **in progress** in the **Status** filter to see executing runs. Definition detail uses
the same [runs browser](src/components/RunsBrowser.tsx) scoped to that definition. Overview shows aggregate
critic run counts.

## Visual render-health tests

Suites in [`visual/`](visual/) each mount one group of components with data from `visual/fixtures/`, so a
change reruns only the suites that show it. They fail on uncaught page errors and unexpected requests.
`navigation` runs the whole app from a web origin to cover links, history and requests.
No checked-in baselines: rendered PNGs are reviewed on the PR (<../../devinfra/pr_visuals/README.md>).
To add a scene, mount it in `<suite>.fixture.tsx` and capture it in `<suite>.test.ts`:

```bash
bazelisk test //props/frontend/visual:visual_file_viewer_test
```

Issue-overlay colors (TP/FP occurrence, critique match, novel finding) are the Tailwind schemes
in <src/lib/colors.ts>; semantics in <../docs/SPEC.md>.
