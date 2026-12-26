// Package environmentruntimeclient holds the routing conventions for calls through the Environments proxy to an
// environment's connected Environment Runtime.
package environmentruntimeclient

import "strings"

// ExpandTarget fills the namespace placeholder in an Environment Runtime proxy target.
func ExpandTarget(template, namespace string) string {
	return strings.ReplaceAll(template, "{namespace}", namespace)
}
