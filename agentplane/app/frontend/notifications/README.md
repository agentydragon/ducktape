# Notification frontend

`mailbox_watch.ts` follows a Session's mailbox status from the Session Dispatcher, which owns the inbox;
the Thread notice badges read it. `dispatcher_subscriptions.ts` follows the Dispatcher's subscriptions,
including provider status. The diagnostics drawer joins source health to the Dispatcher row by
subscription ID. `actions/notifications` owns Action
notification presentation.
