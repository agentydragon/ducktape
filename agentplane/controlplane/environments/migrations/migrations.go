// Package migrations holds the Environments database's SQL migrations. Its Schema and Go migrations
// live in recordstore, beside the store code they reuse.
package migrations

import "embed"

//go:embed *.sql
var Files embed.FS
