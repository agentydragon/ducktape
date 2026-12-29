# App frontend and backend rollout

For an App backend API used only by the App frontend, change the proto and both ends in
one PR. Temporary frontend errors while the images roll out at different times are acceptable
as long as the versions work together once deployed. This allowance does not extend to
persisted data or APIs used by other clients.

# Session browser tests

For a single case, pass `--test_sharding_strategy=disabled` with `--test_filter` so the other
11 shards do not start just to deselect every case. Keep sharding for the full suite.

```bash
bbr test //agentplane/app/browser:test_session_cache_browser --test_sharding_strategy=disabled --test_filter=test_reload_shows_the_saved_session_and_follows_on_from_it
```

The first visit to a seeded Session lists its turns and follows their Events before tail rows appear:
wait for the tail row with `Locator.wait_for(state="visible")`, not a sleep or a longer target timeout.

Use `testing/go_app.py` to launch the Go App or its OIDC issuer. Tests using `testing/integration_fixtures.py`
connect the App to History and other peers through `testing/replication_process.py`. Exercise public HTTP/RPC operations.
Python app configuration models remain a cdk8s input; HTTP response models belong in `testing/models.py`.
