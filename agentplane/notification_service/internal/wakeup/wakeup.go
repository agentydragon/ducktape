// Package wakeup names the Notification Service's committed work and Session subscription wake channels.
package wakeup

const (
	WorkChannel = "agentplane_notification_work"
	// SubscriptionChannel carries a Session ID when its subscriptions change. Both triggers also notify
	// agentplane_notification_inbox, its previous name, until the replicas that listen on it are gone.
	SubscriptionChannel = "agentplane_notification_subscription"
)
