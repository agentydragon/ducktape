# Chrome resource use and sandbox

Evidence behind the [launch settings](../browser.py).

## One shared browser

In the [manual trial](../test_profile_trial.py), sharing one browser and display
saved **403–430 MiB** of PSS across four synthetic profiles with five managed
tabs ([same launch order](https://app.buildbuddy.io/invocation/adc58e87-3df8-4344-8d1d-de254d4e0fa4),
[reversed on restart](https://app.buildbuddy.io/invocation/4eb4b235-3438-4caa-9d59-21aacd1781cb)).
The small test pages don't predict the percentage saved on live sites.

Run `bbr test //attendant:test_profile_trial --nocache_test_results` and inspect
`trial.txt` in the test outputs. The [driver](../profile_trial.py) also checks
identities, authenticated reads and storage across restarts.

## Renderer memory on 2026-12-26 UTC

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

## Graphics

The pod exposes no `/dev/dri`. With default graphics, Chrome passed
`--disable-gpu-compositing` to most renderers, yet the GPU process still
used about 119 MiB PSS. The manual trial runs separate Chrome instances,
shared Chrome, then shared Chrome with `--disable-gpu`, and repeats in
reverse order. Compare the two shared cases in `trial.txt` using
`median_kib` and the per-sample `gpu` field. The [six-start trial](https://app.buildbuddy.io/invocation/6b0e0550-d875-4f54-8de2-194e61d8e158)
averaged 717 MiB shared with default graphics and 652 MiB with
`--disable-gpu`. The GPU process alone fell from 112 to 39 MiB. The
synthetic pages exercise desktop setup and provider reads.

Attendant now passes `--disable-gpu` during enrollment and shared browsing.
Chrome still starts a GPU process. Compare its PSS and the whole pod's PSS
when measuring savings. The trial keeps both graphics modes for comparison.

## Speech and predictions

Two temporary pods on the same node launched Chrome 159 with empty user data
directories and a blank tab. The control explicitly enabled the preemptive
speech download seen on the live volume. The [trimmed launch](../browser.py)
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

## Sandbox

Checked on 2026-12-26 UTC.

A disposable Job on the same node used the deployed runtime at `c133a13`,
Chrome Stable 159.0.8154.112 and Xvfb. It opened `about:blank` with the
[normal browser arguments](../browser.py) except for removing `--no-sandbox`.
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
