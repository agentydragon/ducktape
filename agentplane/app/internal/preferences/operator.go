// Package preferences identifies the operator who owns private App preferences.
package preferences

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// Operator identifies the same OIDC account across browser logins and App replicas.
type Operator struct {
	Issuer  string
	Subject string
}

// OperatorKey partitions operator notifications without putting account details on LISTEN.
func OperatorKey(operator Operator) string {
	data, _ := json.Marshal([2]string{operator.Issuer, operator.Subject})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
