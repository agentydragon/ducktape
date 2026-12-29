package v1alpha1

// The PolicySet and PolicyBinding declaration schemas. The provider sends them to PolicyService, which
// validates them again; these markers make the API server reject a malformed declaration first.

// PolicySetParameters contains the reusable policy grants.
type PolicySetParameters struct {
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=256
	Grants []Grant `json:"grants"`
}

// SessionIdentity selects a specific Identity or the rule's subject.
// +kubebuilder:validation:XValidation:rule="has(self.self) && self.self ? !has(self.name) && !has(self.uid) : has(self.uid)",message="Specify a pinned Identity UID or self, exclusively."
type SessionIdentity struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name,omitempty"`
	// Self names the Identity of the binding's subject, resolved for each lookup.
	Self bool `json:"self,omitempty"`
	// +kubebuilder:validation:Format=uuid
	UID string `json:"uid,omitempty"`
}

type PostgresRule struct {
	// Host is the exact lower-case DNS name presented by PostgreSQL TLS SNI.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)(\.([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?))*$`
	Host string `json:"host"`
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port"`
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=63
	Databases []string `json:"databases"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Username        string `json:"username"`
	ClusterInternal bool   `json:"clusterInternal,omitempty"`
}

type GitSmartHTTPRule struct {
	// +kubebuilder:validation:MinLength=1
	RepositoryURL string        `json:"repositoryUrl"`
	Fetch         bool          `json:"fetch,omitempty"`
	Push          []GitPushRule `json:"push,omitempty"`
}

type GitPushRule struct {
	// +kubebuilder:validation:MinLength=1
	Refs string `json:"refs"`
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:Enum=OPERATION_CREATE;OPERATION_FORCE_PUSH;OPERATION_DELETE
	Operations []string `json:"operations"`
}

type GitHubAPIRule struct {
	APIBaseURL string `json:"apiBaseUrl,omitempty"`
	// +kubebuilder:validation:MinLength=1
	Repository   string                 `json:"repository"`
	PullRequests *GitHubPullRequestRule `json:"pullRequests,omitempty"`
	// CredentialPrincipalID is the GitHub account ID of the credential named by this rule.
	// +kubebuilder:validation:Pattern=`^[1-9][0-9]*$`
	CredentialPrincipalID string           `json:"credentialPrincipalId,omitempty"`
	Stacks                *GitHubStackRule `json:"stacks,omitempty"`
}

// GitHubStackRule grants native stack operations. Writes require the credential principal
// to have authored every member PR and each head to be a matching branch in the repository.
// +kubebuilder:validation:XValidation:rule="!(has(self.create) && self.create || has(self.append) && self.append || has(self.unstack) && self.unstack) || has(self.memberHeadRefs)",message="Stack writes require member head refs."
type GitHubStackRule struct {
	// +kubebuilder:validation:MinItems=1
	MemberHeadRefs []string `json:"memberHeadRefs,omitempty"`
	Unstack        bool     `json:"unstack,omitempty"`
	Read           bool     `json:"read,omitempty"`
	Create         bool     `json:"create,omitempty"`
	Append         bool     `json:"append,omitempty"`
}

type GitHubPullRequestRule struct {
	EditOwn  bool            `json:"editOwn,omitempty"`
	CloseOwn bool            `json:"closeOwn,omitempty"`
	Read     bool            `json:"read,omitempty"`
	Create   *GitHubPRCreate `json:"create,omitempty"`
}

type GitHubPRCreate struct {
	// +kubebuilder:validation:MinItems=1
	HeadRefs []string `json:"headRefs"`
}

// EnvironmentTargets selects Environments in the PolicySet's namespace by UID, by inbox tag, or all of them. The fields
// combine additively.
// +kubebuilder:validation:XValidation:rule="has(self.environments) || has(self.inboxTags) || (has(self.allEnvironments) && self.allEnvironments)",message="Name an Environment or an inbox tag, or set allEnvironments."
type EnvironmentTargets struct {
	// Environments may include multiple UID-only targets without names.
	// +listType=atomic
	// +kubebuilder:validation:MinItems=1
	Environments []EnvironmentTarget `json:"environments,omitempty"`
	// AllEnvironments covers every Environment in the namespace, including ones created later.
	AllEnvironments bool `json:"allEnvironments,omitempty"`
	// InboxTags covers every Environment in the namespace whose `spec.inboxTags` holds one of these when the rule is
	// checked.
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=63
	InboxTags []string `json:"inboxTags,omitempty"`
}

// EnvironmentTarget requires a UID. Only the UID participates in matching.
// +kubebuilder:validation:XValidation:rule="has(self.uid)",message="Specify an Environment UID."
type EnvironmentTarget struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name,omitempty"`
	// UID pins the target to one incarnation of the Environment.
	// +kubebuilder:validation:Format=uuid
	UID string `json:"uid,omitempty"`
}

// EnvironmentSelector matches an Environment when every field it names matches. Rules match when any
// one of their selectors matches.
// +kubebuilder:validation:XValidation:rule="has(self.environment) || has(self.boundIdentity)",message="Name an Environment or a bound Identity."
type EnvironmentSelector struct {
	// Environment matches one Environment by UID.
	Environment *EnvironmentTarget `json:"environment,omitempty"`
	// BoundIdentity matches an Environment whose spec.identity names this Identity when the rule is checked.
	BoundIdentity *BoundIdentitySelector `json:"boundIdentity,omitempty"`
}

// BoundIdentitySelector selects a specific Identity or the rule's subject.
// +kubebuilder:validation:XValidation:rule="has(self.self) && self.self ? !has(self.name) && !has(self.uid) : has(self.uid)",message="Specify a pinned Identity UID or self, exclusively."
type BoundIdentitySelector struct {
	// Name is the exact name of the Environment's bound Identity.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name,omitempty"`
	// Self names the Identity of the binding's subject, resolved for each lookup.
	Self bool `json:"self,omitempty"`
	// UID pins a specific Identity. Self uses the authenticated subject UID.
	// +kubebuilder:validation:Format=uuid
	UID string `json:"uid,omitempty"`
}

// CredentialRef names an EgressCredential in the PolicySet's namespace.
type CredentialRef struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:Required
	Name string `json:"name,omitempty"`
	// UID pins the referenced record. Crossplane resolves an omitted UID during reconciliation.
	UID string `json:"uid,omitempty"`
}

// +kubebuilder:validation:MinItems=1
// +kubebuilder:validation:items:MinLength=1
type ActionNames []string

// IdentityRef names an Identity in the binding's namespace.
// +kubebuilder:validation:XValidation:rule="has(self.name) || has(self.uid)",message="Specify a UID or legacy name."
type IdentityRef struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name,omitempty"`
	// UID pins the referenced record. Crossplane resolves an omitted UID during reconciliation.
	UID string `json:"uid,omitempty"`
}

// Subject is the exclusive recipient of the binding.
// +kubebuilder:validation:XValidation:rule="has(self.allIdentities) ? self.allIdentities && !has(self.identity) : has(self.identity)",message="Specify an Identity or allIdentities: true."
type Subject struct {
	Identity *IdentityRef `json:"identity,omitempty"`
	// AllIdentities grants to every live Identity, including future ones.
	AllIdentities bool `json:"allIdentities,omitempty"`
}

// SetReference identifies a set by UID. Name is retained for authoring and diagnostics.
// +kubebuilder:validation:XValidation:rule="has(self.name) || has(self.uid)",message="Specify a UID or legacy name."
type SetReference struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name,omitempty"`
	UID  string `json:"uid,omitempty"`
}
