// Package migrations holds the Policy Controller database's SQL migrations. Its Schema and Go migrations
// live in identitystore, beside the store code they reuse.
package migrations

import "embed"

//go:embed *.sql
var Files embed.FS
