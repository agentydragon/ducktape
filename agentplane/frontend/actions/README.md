# Action frontend

The `actions/` packages own Action display and operator workflows. `mcp/` owns the MCP server
settings view and its linkage client. The Settings dialog in `../settings/dialog.tsx` composes the
view. `actions/notifications` remains Action-specific notification presentation; Notification
Service inboxes live in `../notifications`.

Each renderer group has a screenshot suite under `//agentplane/frontend/actions/visual`, for example
`bbr test //agentplane/frontend/actions/visual:visual_github_test`. The suite mounts the production
sidebar, detail, and history cards with that group's renderer map. Session Actions live in
`rendering/{environments,sessions,history}` and `rendering/history_wait.tsx`;
`rendering/session_widgets.tsx` holds the widgets they share. The reflected groups are keyed by the
generated method descriptor (`rpc.ts`), so arguments and results type-check against the RPC's
messages and decode with `fromJson`. The hand-written `history_wait` group has no messages; zod
checks its JSON. A payload that does not decode renders as recorded data. Their notification
formatters and safe read scopes stay React-free in `notifications/` and
`reads/{environments,sessions,history,history_wait}.ts`. Register new groups
in the App catalog in `rendering/index.tsx` and in `visual_groups.bzl`. The catalog test checks group
coverage, and each browser suite checks that every registered Action has a named example.

For extra approval and receipt states, use `//agentplane/frontend/actions/visual:visual_action_cards_test`.
Each case mounts one production card at its routed width. Capture the card or the disclosure whose
state changes. Keep route, navigation and queue interactions in the full-app visual tests.

## Sticky receipt regression test

Run the focused Chromium test when changing how the visual harness scrolls or repaints sticky
headings. The target is manual because Chromium intermittently renders the same heading one
device pixel away after a scroll round trip.

```sh
bbr test //agentplane/frontend/actions/visual:visual_sticky_receipt_test \
  --runs_per_test=10 --nocache_test_results --test_output=errors
```

The test opens the mobile Home Assistant update receipt and captures it at the bottom of the
page. It scrolls up one CSS pixel, waits for paint and returns, then repeats with two pixels.
Each return must restore the scroll position, heading bounds and exact image. On failure,
compare the expanded and returned captures in the test outputs. A passing run alone cannot establish that the intermittent shift is fixed.
