// Package wakeup names the Notification Service's committed work and Session subscription wake channels.
package wakeup

const (
	GitHubReceiptChannel = "agentplane_github_receipt"
	WorkChannel          = "agentplane_notification_work"
	// SubscriptionChannel carries a Session ID when its subscriptions change.
	SubscriptionChannel = "agentplane_notification_subscription"
)
