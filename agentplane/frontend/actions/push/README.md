# Push

This package owns Action approval Web Push settings and the service worker that presents and handles those notifications. The worker bundle is served at the existing `/sw.js` URL by `frontend/serving`.

The notification rendering in `actions/notifications` remains the shared Action presentation used by the worker. This package is separate from the Dispatcher mailbox UI in `frontend/notifications`.

When one waiting Action has a supported integration preview, this browser can opt in to showing
live Gmail subjects or Tana node names in its notification. The preference defaults to off and
is stored in the browser for both the page and worker. The authenticated worker reads the names
from the saved request at delivery time. Delivery still works when the lookup fails. The web push
payload carries no integration metadata.

An Environment, volume or Session Action's notification names the record it touches, as in
"Delete the workspace volume of environment review-box". The worker looks up the Environment's
name, the volume's purpose and Environment, or the Session's title when it shows the notification,
without the opt-in. A record it cannot read goes by the start of its ID.

When the last Action leaves the queue, the server skips Web Push because browsers may
show a fallback notification for a push without a visible notice. An open app instead
asks the worker to dismiss the existing notification when its live watch catches up
empty or drains. The worker checks the queue again to protect newer arrivals.
If all tabs are closed or suspended, a decision elsewhere can leave a notification
until the app catches up again, another push arrives or the user dismisses it.
Decision buttons recheck the request and version before submitting.
