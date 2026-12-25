# Docker fixture timeouts on RBE

The unresolved boundary is Docker container startup after image loading. The August timeout
measurements motivate that diagnosis, but do not establish the cause.

The clearest measurement was `//haku/console:test_operator_identity`: it timed out after
308.8s in a full run and passed alone in 27.7s ([PR #4014](https://github.com/agentydragon/ducktape/pull/4014)).
The timed-out test log stopped after a `fastapi.testclient` warning, before collection. That
shows no pytest progress; silence alone does not identify the blocked step.

Each Docker-backed Bazel target has its own pytest process and session fixture. PostgreSQL
setup loads the Ryuk and database images, then calls `container.start()`. Before the per-tag
lock, concurrent callers sharing a daemon could all see an image miss and import the same
layers at once. Neither those measurements nor the [later OCI comparison](../../debug/oci_loader_benchmark/README.md)
establish that the affected actions shared a daemon and lock filesystem. We don't know how
much of the Haku timeout went to image import.

The [OCI loader](../../oci/oci.py) locks by image reference and rechecks after acquiring the
lock. See `_already_loaded` there for why it checks both the layout digest and daemon image ID.
That lock does not serialize or bound container starts.

On a recurrence, open `container_setup.log` in the Bazel undeclared outputs.
[`start_postgres_container`](../../../testing/postgres_fixtures.py) flushes each timing as it
arrives, so the log can separate lock wait, image import and time in `container.start()`
even when pytest has yet to print anything.
