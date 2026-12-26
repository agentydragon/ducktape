-- +goose Up
-- Dispatcher assigns Actions directly and cancels subscriptions under the
-- Session admission lock before closing or archiving the Session.
DROP TRIGGER route_action_subscription ON public.mailbox_subscription;
DROP FUNCTION public.route_action_subscription();
DROP TRIGGER cancel_mailbox_subscriptions ON public.session;
DROP FUNCTION public.cancel_mailbox_subscriptions();
