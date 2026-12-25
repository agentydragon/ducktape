package model

// Identity is an Identity incarnation in the policy namespace; the UID distinguishes one recreated
// under the same name.
type Identity struct {
	Name string
	UID  string
}
