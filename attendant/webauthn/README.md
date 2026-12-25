# Desktop security keys

## Sign in

Use a Chrome viewer with the [remote desktop policy](https://chromium.googlesource.com/chromium/src/+/main/components/policy/resources/templates/policy_definitions/Miscellaneous/WebAuthenticationRemoteDesktopAllowedOrigins.yaml)
for the exact Attendant HTTPS origin. In `chrome://policy`, look for
`WebAuthenticationRemoteDesktopAllowedOrigins`. This policy trusts **every
script on that origin** to request authentication on behalf of other sites.
Keep the viewer isolated from untrusted content.

Open the profile's desktop. Select **Enable local key** before starting the
security key step. Once the button reads **Disable local key**, repeat any
prompt already open in the remote browser. Check both the origin and relying
party in the local prompt. Choose **Use local key** and follow the local
browser's instructions. Decline any request you didn't initiate.

Forwarding covers sign-in requests from **any tab in that profile**, including
provider tabs. It excludes registration, cross-origin frames and optional
authenticator extensions. **Disable local key**, leaving the desktop or ending
the owner session stops forwarding. A later viewer must enable it again.

## How it works

At startup Attendant packs the bundled extension with a temporary signing key.
The image links Chrome's install policy and native host manifest to two files
in the container's writable temporary directory. Both specify the freshly
generated extension ID. Chrome installs the CRX from the local filesystem.
The extension never runs on the workstation.

Chrome launches the [native messaging host](https://developer.chrome.com/docs/extensions/develop/concepts/native-messaging)
for the extension. It connects to a private Unix socket unique to that browser.
The [WebAuthn proxy](https://developer.chrome.com/docs/extensions/reference/api/webAuthenticationProxy)
attaches only on the viewer's request. Text frames on the existing authenticated
desktop WebSocket carry requests, cancellations and replies. Binary frames
carry VNC. Each attachment has a fresh session ID and the extension accepts
only the current request ID. The viewer passes Chrome's origin override to
its own WebAuthn implementation after local confirmation. The remote site
receives the resulting signed assertion. No USB device is exposed to the pod.

## Test

Run `bbr test //attendant/webauthn:test_forwarding`. The test runs the real
Attendant desktop, extension and profile in the image. A second container
runs a viewer with a machine policy and a virtual USB authenticator. The
synthetic relying party checks both ordinary and manual sign-in. It verifies the signature, challenge, credential ID,
origin, RP ID hash and user presence. Physical hardware and third-party
login pages still need a manual trial.

[Chrome 159](https://chromium.googlesource.com/chromium/src/+/refs/tags/159.0.8154.112/chrome/browser/webauthn/chrome_web_authentication_delegate_base.cc)
reported the viewer policy as valid but rejected the request on an
unaffiliated profile. The shared Playwright headless shell is also 159.
[Chrome 161](https://chromium.googlesource.com/chromium/src/+/refs/tags/161.0.8219.4/chrome/browser/webauthn/chrome_web_authentication_delegate_base.cc)
accepts machine policy without profile affiliation. Remove the test-only
Beta layer once Attendant's Stable pin supports this.
