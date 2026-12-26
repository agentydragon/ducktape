# Attendant rollout

[Operator guide](README.md) · [Provider boundary](AGENTS.md) · [Configured connections](../cluster/cdk8s/attendant.py)

## Rollout checks

Measure successful reads for the intended account and how often the owner must intervene.
Record failures that require more than one managed document.

1. Exercise redirects, popups, viewer reconnects and concurrent reads. Replace a
   [managed document](README.md#managed-documents) during a read and verify stale
   observations and results cannot reach callers.
2. Restart with one profile stopped and another paused. Verify saved preferences,
   account checks and isolation. **Synthetic profiles only** for destructive reset,
   failed deletion, retry and restart during deletion.
3. Beyond the [image](test_image.py) and [forwarding](webauthn/test_forwarding.py)
   tests, check a real security key with a compatible viewer when prompted.
4. Compare `openai` and `openai-alt` credit grants and `anthropic` organization
   balances with their billing pages. Verify the three scheduled dashboard reads
   and denial outside the [gateway allowlist](../cluster/cdk8s/attendant-nginx.conf.template).
5. Verify [both identities on `openai-main`](README.md#cluster-access) and check
   ChatGPT pagination and renewal alongside OpenAI Platform.
6. Repeat reads after viewer disconnect, Pod restart and real credential renewal
   with tabs in the background. Check session loss and recovery after sign-in.

## Future work

- Check whether useful API requests reveal expired sessions early enough to
  reduce provider polling. Keep detection for idle accounts.
- Add a timestamped last success and failure, an actionable notification on
  transition to an owner problem and automatic resolution after verification.
- Consider owner-only diagnostic recordings of provider traffic. An initial
  proposal keeps unredacted requests and responses for at most 24 hours or
  256 MiB per profile, whichever comes first. Exclude owner windows and login
  flows, separate recordings from logs and metrics, mark truncation and
  provide deletion. Recordings can contain reusable credentials.
- Revisit local session import only if a login warrants platform-specific work.
  Keep incompatible adapters under `x/` in Gaffer until ported or retired.

## Browser isolation

Keep the four existing profiles in one trust boundary for now. Before adding a
profile that must be isolated from the others, try one disposable browser worker
with its own volume and credentials. Do not give that worker the dashboard's
owner credential or a fetch token that works on other profiles.

### Sandbox check on 2026-12-26 UTC

A disposable Job on the same node used the deployed runtime at `c133a13`,
Chrome Stable 159.0.8154.112 and Xvfb. It opened `about:blank` with the
[normal browser arguments](browser.py) except for removing `--no-sandbox`.
The profile lived on an empty volume. The Job had no network access, mounted
credentials, service account token or production data.

The Job matched the deployment's UID 1000, `hostUsers: false`, read-only root,
`RuntimeDefault` seccomp profile, dropped capabilities and disabled privilege
escalation. Chrome reported that its setuid sandbox was not running as root.
Creating namespaces failed with `Operation not permitted`. The zygote exited
with code 82 and Chrome exited with status 133 before loading a page.

This rules out simply removing the flag under the current settings. The run
did not identify which restriction blocked namespace creation. The
[pod user namespace](https://kubernetes.io/docs/concepts/workloads/pods/user-namespaces/)
maps pod users to host IDs. Chrome still needs to set up its own sandbox inside
the pod. Keep the pod restrictions in place.

### What each boundary protects

TODO: Compare running each profile’s Chrome and Xvfb in a separate container
in Attendant’s pod with giving each profile its own pod. Include how Python
would start and stop browsers and reach each desktop. A shared directory
per profile could carry the [native messaging socket](webauthn/native.sh)
between containers. Check which process namespaces, mounts and credentials
each browser can access, and account for the shared pod network.

- **Chrome sandbox.** Constrains a compromised renderer within a browser.
  Restoring it would benefit every profile, including a single-profile pod.
  Retest with a fresh profile if the node runtime or Chrome changes.
- **One worker pod per profile.** Limits access to other profiles if a browser
  process is compromised. This requires separate storage, per-worker credentials
  and network rules that prevent workers from reaching one another. Copying the
  current Deployment would duplicate access to the same volume and credentials.
  Providers sharing a profile would still share a browser.

A split adds routing and storage management. Keep owner authentication, the
session database and request routing in one service. Test with two synthetic
profiles first. Verify that the owner can reach each desktop, a worker cannot
read its peer's data or use its tokens, and restarting one leaves the other's
reads available. Measure idle memory and startup time before migrating any
saved login.
