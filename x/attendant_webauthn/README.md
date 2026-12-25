# Attendant WebAuthn experiment

Run `bbr test //x/attendant_webauthn:test_forwarding`. This Docker test runs
Attendant's Chrome Stable 159 as the remote browser and Chrome Beta 161 as
the local viewer in separate containers.
All sites, credentials and browser policies belong to the test. The extension
has no production installation path.

1. The local browser registers a virtual USB authenticator at `http://localhost`.
   The test retains the registration public key.
2. The remote browser installs a freshly packaged Manifest V3 extension from a
   loopback update server. The [Chrome extension API](https://developer.chrome.com/docs/extensions/reference/api/webAuthenticationProxy)
   delivers the shop's authentication request to its service worker.
3. The test carries the request to `https://viewer.test` in the local browser.
   Only that viewer has the [remote desktop policy](https://chromium.googlesource.com/chromium/src/+/main/components/policy/resources/templates/policy_definitions/Miscellaneous/WebAuthenticationRemoteDesktopAllowedOrigins.yaml)
   in the test. The local browser prompts its virtual key and returns an assertion.
4. The extension completes the request. The test verifies the signature, challenge,
   origin, relying party, credential ID and user presence on the remote result.

The extension communicates with the harness over a loopback WebSocket. The
harness uses Playwright to drive the synthetic pages and deliver messages to
the local viewer. CDP supplies the virtual authenticator. The test also checks
that the extension refuses registration and unrelated sites, reports cancellation
and ignores a late response after the next request has started.

This experiment doesn't exercise a physical key, an actual desktop session
or a third-party login. Both browsers run headless under test control.

## Why the viewer runs Beta

In the Stable 159 control, Chrome showed the policy as mandatory and valid
but rejected the viewer's WebAuthn call with `NotAllowedError`. [Chrome 159](https://chromium.googlesource.com/chromium/src/+/refs/tags/159.0.8154.112/chrome/browser/webauthn/chrome_web_authentication_delegate_base.cc)
requires an enterprise-affiliated profile. [Chrome 161](https://chromium.googlesource.com/chromium/src/+/refs/tags/161.0.8219.4/chrome/browser/webauthn/chrome_web_authentication_delegate_base.cc)
also accepts machine policy. Drop the test-only Beta layer when Attendant's
Stable pin supports that policy on an unaffiliated profile.

## Before a hosted trial

The local policy gives the viewer origin authority to request authentication
for other sites. Treat all code on that origin as trusted. Restrict forwarding
to an active owner session, confirm the site locally, and cancel pending requests
on disconnect. Installing a managed extension on a hosted browser and granting
a local viewer that authority are separate deployment decisions.
