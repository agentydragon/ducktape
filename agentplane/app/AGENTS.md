# App frontend and backend rollout

For an App backend API used only by the App frontend, change the proto and both ends in
one PR. Temporary frontend errors while the images roll out at different times are acceptable
as long as the versions work together once deployed. This allowance does not extend to
persisted data or APIs used by other clients.

# Session browser tests

Session browser cases live in the cache, delivery, drafts, navigation, observation, and volume
targets, with 7 shards total. For a single case, filter its owning target and pass
`--test_sharding_strategy=disabled` so sibling shards in that target do not start. Keep the
configured shard counts for the full suite.

```bash
bbr test //agentplane/app/browser:test_session_delivery_browser --test_sharding_strategy=disabled --test_filter=test_settled_command_reason_survives_leaving_the_tail_and_reload
```

A browser case earns its place by crossing processes: the built SPA against the real App, History and
Dispatcher. Test one component's behavior (delivery recovery, the window's cursors, the fold, layout)
in its frontend vitest spec or TS visual suite instead.

The first visit to a seeded Session lists its turns and follows their Events before tail rows appear:
wait for the tail row with `Locator.wait_for(state="visible")`, not a sleep or a longer target timeout.

Use `testing/go_app.py` to launch the Go App or its OIDC issuer. Tests using `testing/integration_fixtures.py`
connect the App to History and other peers through `testing/replication_process.py`. Exercise public HTTP/RPC operations.
Python app configuration models remain a cdk8s input; HTTP response models belong in `testing/models.py`.
