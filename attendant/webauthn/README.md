# Desktop security keys

## Sign in

Use a Chrome viewer with the [remote desktop policy](https://chromium.googlesource.com/chromium/src/+/main/components/policy/resources/templates/policy_definitions/Miscellaneous/WebAuthenticationRemoteDesktopAllowedOrigins.yaml)
for the exact Attendant HTTPS origin. In `chrome://policy`, look for
`WebAuthenticationRemoteDesktopAllowedOrigins`. This policy trusts **every
script on that origin** to request authentication on behalf of other sites.
Keep the viewer isolated from untrusted content.

Choose **Sign in** beside the provider. The viewer starts forwarding when
the desktop connects. Wait for **Disable local key** before following the
**Continue to** link in remote Chrome. If a prompt was already open, restart
that sign-in step. Check both the origin and relying party in each local
prompt. The prompt names the requesting profile. Choose **Use local key** to continue with your browser or **Decline**
if you didn't initiate the request.

Forwarding covers sign-in requests from **any tab in any configured profile**, including
provider tabs. It excludes registration, cross-origin frames and optional
authenticator extensions. Choose **Disable local key** to restore remote
Chrome's normal WebAuthn handling. **Enable local key** resumes forwarding.
Leaving the desktop or ending the owner session stops forwarding. Each new
desktop connection starts with forwarding enabled.

## How it works

The [browser controller](../README.md#managed-documents)
and security key forwarding share one Chrome extension. Attendant stores
its signing key, version and signed package under `.extension/` in the persistent
state directory, outside individual profiles. Protect that directory like the
profiles. The key determines the extension ID that Chrome associates with the
**Allow User Scripts** toggle. Losing the identity requires approval again.

Attendant rebuilds the package when extension files, host permissions or local
login links change. Provider scripts arrive over native messaging, so updating
their code leaves the package unchanged. The Chrome install policy and native
host manifest in the container's writable temporary directory both specify
the stable ID. Chrome installs the CRX from the local filesystem.
For persistent profiles, [Chrome’s extension policy](https://support.google.com/chrome/a/answer/9867568?hl=en)
uses the same local update URL for subsequent installs and requires at least
the packaged version. Otherwise Chrome can keep running an old controller
after the native host has changed. The workstation needs only the viewer policy.

Chrome launches the [native messaging host](https://developer.chrome.com/docs/extensions/develop/concepts/native-messaging)
for the extension. The host connects to a private Unix socket. The port carries
tab commands, session observations and proxy reads even without a viewer.

On a dedicated browser socket, Attendant sends `enroll` with the configured
profile name. The extension saves it in `chrome.storage.local` only if absent.
On a shared socket, Attendant sends `identify` without a name. Either way,
the extension replies with `hello` and its stored name before reporting
permissions. Attendant rejects missing, unexpected and duplicate identities.
The name selects a relay within the trusted installation. Anyone with direct
access to the socket could claim a name, so protect the socket like the profiles.

The service starts a temporary dedicated browser only for new, staged or reset
profiles. The shared browser uses one native socket and a distinct extension
port per profile. Enrollment needs no user-script permission.

The [WebAuthn proxy](https://developer.chrome.com/docs/extensions/reference/api/webAuthenticationProxy)
attaches when the viewer sends its initial enable message. Text frames on
the authenticated desktop WebSocket carry requests, cancellations and replies.
Binary frames carry VNC. Each profile attachment has a fresh session ID. Attendant routes
replies by session, then the extension checks the request ID. This keeps
identical request numbers in two profiles separate. The viewer declines
a second simultaneous request while a prompt is active. The viewer passes Chrome's origin override to
its own WebAuthn implementation after local confirmation. The remote site
receives the resulting signed assertion. No USB device is exposed to the pod.

## Test

Run `bbr test //attendant/webauthn:test_forwarding`. The test runs the real
Attendant desktop, extension and profile in the image. A second container
runs a viewer with a machine policy and a virtual USB authenticator. The
test checks automatic attachment, follows the local sign-in link, then declines
and cancels challenges. On a successful assertion it verifies the signature,
challenge, credential ID, origin, RP ID hash and user presence. It also checks
rejection of registration and an untrusted viewer origin, reconnects after
disabling forwarding and closes the viewer during a pending request.
Physical hardware and third-party login pages still need a separate trial.

[Chrome 159](https://chromium.googlesource.com/chromium/src/+/refs/tags/159.0.8154.112/chrome/browser/webauthn/chrome_web_authentication_delegate_base.cc)
reported the viewer policy as valid but rejected the request on an
unaffiliated profile. The shared Playwright headless shell is also 159.
[Chrome 161](https://chromium.googlesource.com/chromium/src/+/refs/tags/161.0.8219.4/chrome/browser/webauthn/chrome_web_authentication_delegate_base.cc)
accepts machine policy without profile affiliation. Remove the test-only
Beta layer once Attendant's Stable pin supports this.
