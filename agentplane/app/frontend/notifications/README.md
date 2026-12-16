# Notification frontend

`mailbox_watch.ts` follows a Session's mailbox status from the Session Dispatcher, which owns the inbox;
the Thread notice badges read it. `dispatcher_subscriptions.ts` follows the Dispatcher's subscriptions,
which the diagnostics drawer lists beside legacy ones. `inbox_watch.ts` owns the Notification Service decoding and watch
timeouts the Thread and Sandbox diagnostics drawer still uses. `actions/notifications` owns Action
notification presentation.
