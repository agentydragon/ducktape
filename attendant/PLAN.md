# Attendant rollout

[Operator guide](README.md) · [Provider boundary](AGENTS.md) · [Configured connections](../cluster/cdk8s/attendant.py)

## Rollout checks

Measure successful reads for the intended account and how often the owner must intervene.
Record failures that require more than one managed document.

1. Exercise redirects, popups, viewer reconnects and concurrent reads. Replace a
   [managed document](README.md#managed-documents) during a read and verify stale
   observations and results cannot reach callers.
2. Stop Chrome, pause one profile, restart the service, then start Chrome. Verify saved preferences,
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

## Offline cutover

1. Hold the runtime image rollout before merging. Drain proxy callers, exit
   the desktop and stop the old workload. Keep a consistent offline snapshot
   of the entire volume and record the previous image digest. Check free space
   before staging copies. The deployed claim is only 4 GiB.
2. Work on a copy under `/data/profiles` with no Chrome process using it.
   Preserve `.extension/` (especially its signing key) and each
   `<name>/.attendant.json`. Move each old user data directory, including
   `Default` and `Local State`, to `.enroll/<name>/`, leaving the preferences
   at the original path. Keep names unchanged. Start each profile paused
   (`paused: true` in its JSON preferences). Review previously stopped
   profiles and disable any providers that should stay off. A root
   `.stopped` file keeps the entire browser stopped.
3. Start the new image. If `.stopped` exists, choose **Start Chrome** to
   begin enrollment. Otherwise enrollment starts automatically. Before
   opening shared Chrome, the supervisor enrolls each staged profile in
   an isolated browser and moves its closed `Default`
   directory to `.chrome/Profile <name>`. It takes the first browser's
   `Local State` when initializing the shared directory. Staging directories
   are disposable. The service refuses an unstaged old layout.
4. Check all expected connections and identities on the desktop, including
   both accounts on the same site. With callers still drained, resume each
   previously active profile and verify authenticated reads. Recheck after
   restarting Chrome before restoring traffic.
5. To roll back, stop the workload and restore the entire original snapshot
   and image together. Never run both copies against live sites at once.
   A provider may invalidate a session server-side even after restoring files.

## Memory baseline

Before sharing Chrome, at 03:01 UTC on 2026-12-26, about 57 minutes after startup, all five connections
were ready. The measured processes used **1.91 GiB** in total with runtime
`c133a13` and providers `84f20a7`. Peak usage remains unmeasured.

| Profile       | Providers                 | Open tabs | Chrome (MiB) | With Xvfb and socat (MiB) |
| ------------- | ------------------------- | --------: | -----------: | ------------------------: |
| `primary`     | Anthropic                 |         3 |          369 |                       385 |
| `alternate`   | OpenAI Platform           |         3 |          423 |                       439 |
| `openai-main` | OpenAI Platform + ChatGPT |         4 |          601 |                       619 |
| `thrive`      | Thrive Market             |         3 |          404 |                       422 |

The total also includes Python (87 MiB) and Chrome crash handlers (5 MiB).
Figures are rounded. The separate billing container used 8 MiB in `kubectl top`.

To repeat, sum proportional set size (PSS) from `/proc/<pid>/smaps_rollup`
by Chrome process tree. Identify each root by `--user-data-dir`, include its
native messaging bridge and match Xvfb by display. PSS divides shared pages
among processes. Summing `attendant_browser_rss_bytes` counts them repeatedly.

For capacity planning, the runtime container had a 2 GiB request and a 4 GiB
limit. Its cgroup charged 2,128 MiB including cache. Subtracting inactive file
pages gave a working set of 1,716 MiB. These measures account for shared pages
and cache differently from PSS.

TODO: Measure how much RAM an additional provider costs. The two OpenAI
profiles differed by 180 MiB, but they also used different accounts and tabs.
Compare the same workload with one provider, two in one profile and two in
separate profiles. After [desktop tab cleanup](README.md#managed-documents)
rolls out, repeat the baseline with five managed tabs. Check that reads
and session renewal still work.

## Sharing one Chrome instance

Sharing one browser and display saved **403–430 MiB** across four synthetic
profiles with five managed tabs. The second trial reversed the window launch
order on restart and checked that Chrome had exactly one or four browser
processes as expected. About 151 MiB of the second trial's savings came from
browser processes and 105 MiB from GPU processes. These small pages don't
predict the percentage saved on live sites.

| Trial                                                                                            | Four browsers (MiB) | Shared (MiB) | Saved (MiB) |
| ------------------------------------------------------------------------------------------------ | ------------------: | -----------: | ----------: |
| [Same order](https://app.buildbuddy.io/invocation/adc58e87-3df8-4344-8d1d-de254d4e0fa4)          |               1,162 |          759 |         403 |
| [Reversed on restart](https://app.buildbuddy.io/invocation/4eb4b235-3438-4caa-9d59-21aacd1781cb) |               1,179 |          750 |         430 |

Both original trials ran separate, shared, shared, then separate browsers. For each
start we waited four seconds after all five connections were ready, then took
the median of three PSS totals one second apart. Each total includes Chrome,
Xvfb and socat and excludes the Python service and test driver. We averaged
the two starts for each layout and rounded after computing the difference.

The [manual test](test_profile_trial.py) creates four different logins on
one origin and a fifth tab on another origin. It grants **Allow User Scripts**
on the shared desktop, stops Chrome, then disables sign-in. It prepares four
independent roots from the closed profiles and copies the first
browser's `Local State` and each `Default` directory into a distinct slot under
one new user data directory. No cookie database is edited. All five tabs
retained their expected HttpOnly cookie, local storage and IndexedDB markers
on both shared starts. Provider scripts ran without another approval.
Reopening the original directories also worked.

Run `bbr test //attendant:test_profile_trial --nocache_test_results` and inspect
`trial.txt` in the test outputs. The [driver](profile_trial.py) starts one window,
then launches the remaining three concurrently. On restart it starts with
the last profile. It checks the browser count, tab counts and authenticated
reads before recording memory.

The original measurements used launch order to select the native messaging
socket. The trial now uses [persistent profile names](webauthn/README.md#how-it-works)
and one socket for the shared browser. After sampling, it disconnects all four
extensions simultaneously and checks each identity and authenticated read again.
Finally it moves the original shared directory aside, restarts the service
with four staged roots and checks all five reads and storage markers again.

Check key forwarding and desktop handback during the [cutover](#offline-cutover).
A shared display exposes all windows to the viewer, and restarting Chrome interrupts every profile. Real services may invalidate a
copied session. Keep the original directories offline and verify each account
before resuming traffic.

### Starting with a disconnected extension

The [supervisor](browser.py) originally waited up to 30 seconds for the first profile's
extension to connect before opening the other windows. A [disposable trial](https://app.buildbuddy.io/invocation/5c5b95a0-0ae0-4c8d-b806-b9e82f415b8b)
rejected one enrolled profile's native handshake on each start. With the first
profile disconnected, `/healthz` returned 503 and all five reads returned
409 `not_ready` at 8 and 36 seconds. Chrome had restarted once by the second
check. With the last profile disconnected, health returned 200 and all four
reads on the other profiles returned the expected accounts at 8 seconds.

The trial also waited for `SingletonLock` to name the launched PID and
`SingletonSocket` to resolve to a socket instead of waiting for the extension.
All healthy profiles served the correct accounts at 8 seconds on three starts
(first profile disconnected twice, last once). Only the disconnected profile's
reads returned 409. See `probe.jsonl` in the test outputs.

The supervisor now checks the listener PID with Linux `SO_PEERCRED` before
opening more windows. The [profile trial](profile_trial.py) covers stale
sockets, Chrome exiting before the next window opens, and reads with the
first or last extension disconnected.

## Shared browser measurements on 2026-12-26 UTC

With all five providers ready, Chrome Task Manager showed 16 ordinary
renderers and four extension renderers. Group rows by **process ID** before
joining them to `/proc/<pid>/smaps_rollup`. Dedicated workers and multiple
address-bar tasks can share a process. The table reports PSS for renderers
only, sampled around 05:17 UTC with runtime `fd25d02`.

| Work                        | Processes | MiB |
| --------------------------- | --------: | --: |
| Thrive orders               |         1 | 212 |
| ChatGPT                     |         1 | 173 |
| OpenAI billing              |         2 | 155 |
| Anthropic billing           |         1 | 112 |
| Stripe frames               |         6 | 118 |
| Chrome address bar          |         4 |  98 |
| Spare renderer              |         1 |   8 |
| Attendant extension workers |         4 |  52 |

Each billing page loaded frames from `js.stripe.com` and `stripe.network`.
Each profile had one address-bar renderer and one extension worker.
`attendant_tabs` reported exactly five tabs. Site isolation remains enabled.

### Graphics

Before the change, the pod exposed no `/dev/dri`. Chrome already passed
`--disable-gpu-compositing` to most renderers, yet the GPU process still
used about 119 MiB PSS. The manual trial now runs separate Chrome instances,
shared Chrome, then shared Chrome with `--disable-gpu`, and repeats in
reverse order. Compare the two shared cases in `trial.txt` using
`median_kib` and the per-sample `gpu` field. The [six-start trial](https://app.buildbuddy.io/invocation/6b0e0550-d875-4f54-8de2-194e61d8e158)
averaged 717 MiB shared with default graphics and 652 MiB with
`--disable-gpu`. The GPU process alone fell from 112 to 39 MiB. The
synthetic pages exercise desktop setup and provider reads.

Attendant now passes `--disable-gpu` during enrollment and shared browsing.
Chrome still starts a GPU process. Compare its PSS and the whole pod's PSS
when measuring savings. The trial keeps both graphics modes for comparison.

### Speech and predictions

Two temporary pods on the same node launched Chrome 159 with empty user data
directories and a blank tab. The control explicitly enabled the preemptive
speech download seen on the live volume. The [trimmed launch](browser.py)
used 122 MiB of disk after updates, versus 632 MiB for the control.
The difference came from the speech engine and US English model (about
232 MiB installed and 231 MiB of cached packages) and the optimization model
store (46 MiB). Both received Safe Browsing and certificate updates.

Chrome [registers the text-to-speech component on Linux](https://chromium.googlesource.com/chromium/src/+/refs/tags/159.0.8154.112/chrome/browser/component_updater/registration.cc)
even with automatic installation disabled. Its package and extracted files
still occupy about 48 MiB. Keep component updates enabled.
[Previously registered speech packs](https://chromium.googlesource.com/chromium/src/+/refs/tags/159.0.8154.112/components/soda/soda_installer.cc)
can remain active until Chrome's cleanup deadline. Changing the startup
flags alone does not clear existing downloads.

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
