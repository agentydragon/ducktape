package v1alpha1

import "k8s.io/apimachinery/pkg/runtime"

// The PolicySet and PolicyBinding declaration schemas. The provider sends them to PolicyService, which
// validates them again; these markers make the API server reject a malformed declaration first.

// PolicySetParameters contains the reusable policy rules.
type PolicySetParameters struct {
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=256
	Rules []Rule `json:"rules"`
}

type RoleRef struct {
	// +kubebuilder:validation:Enum=Role;ClusterRole
	Kind string `json:"kind"`
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// Rule is shared by policy consumers; each consumer handles its own Type.
// +kubebuilder:validation:XValidation:rule="!has(self.hosts) || !self.hosts.exists(h, h == '*') || (!has(self.credentialRef) && (!has(self.clusterInternal) || !self.clusterInternal))",message="A blanket host rule cannot set clusterInternal or credentialRef."
// +kubebuilder:validation:XValidation:rule="self.type == 'kubernetes_role_binding' ? (has(self.role) && has(self.namespaces) && !has(self.clusterRole) && !has(self.hosts) && !has(self.methods) && !has(self.paths) && !has(self.clusterInternal) && !has(self.credentialRef) && !has(self.policy) && !has(self.targets) && !has(self.environments)) : self.type == 'kubernetes_cluster_role_binding' ? (has(self.clusterRole) && !has(self.role) && !has(self.namespaces) && !has(self.hosts) && !has(self.methods) && !has(self.paths) && !has(self.clusterInternal) && !has(self.credentialRef) && !has(self.policy) && !has(self.targets) && !has(self.environments)) : self.type in ['gitSmartHttp', 'githubApi', 'postgres'] ? (has(self.credentialRef) && !has(self.hosts) && !has(self.methods) && !has(self.paths) && !has(self.clusterInternal) && !has(self.role) && !has(self.clusterRole) && !has(self.namespaces) && !has(self.policy) && !has(self.targets) && !has(self.environments)) : self.type == 'egress' ? (has(self.hosts) && !has(self.role) && !has(self.namespaces) && !has(self.clusterRole) && !has(self.policy) && !has(self.targets) && !has(self.environments)) : (self.type in ['session_inbox_access', 'session_access', 'environment', 'storage_pool']) ? (!has(self.role) && !has(self.namespaces) && !has(self.clusterRole) && !has(self.hosts) && !has(self.methods) && !has(self.paths) && !has(self.clusterInternal) && !has(self.credentialRef) && !has(self.policy)) : has(self.policy) && !has(self.role) && !has(self.namespaces) && !has(self.clusterRole) && !has(self.hosts) && !has(self.methods) && !has(self.paths) && !has(self.clusterInternal) && !has(self.credentialRef) && !has(self.targets) && !has(self.environments)",message="Rule fields must match type."
// +kubebuilder:validation:XValidation:rule="self.type == 'storage_pool' ? (has(self.operations) && self.operations == ['read'] && !has(self.targets) && !has(self.environments)) : self.type == 'session_access' ? (has(self.operations) && !has(self.targets) && !has(self.environments) && self.operations.all(o, o in ['read','control','create'])) : self.type == 'session_inbox_access' ? (has(self.operations) && has(self.targets) && !has(self.environments) && self.operations.all(o, o == 'send_message')) : self.type == 'environment' ? (has(self.operations) && has(self.environments) && !has(self.targets) && self.operations.all(o, o == 'read' || o == 'resume' || o == 'bind_session')) : (!has(self.operations) && !has(self.targets) && !has(self.environments))",message="Rule fields must match type."
// +kubebuilder:validation:XValidation:rule="self.type != 'environment' || !self.operations.exists(o, o == 'bind_session') || self.environments.all(e, !has(e.sandbox) || has(e.boundIdentity))",message="bind_session on a named Sandbox must name its bound Identity."
// +kubebuilder:validation:XValidation:rule="has(self.gitSmartHttp) == (self.type == 'gitSmartHttp') && has(self.githubApi) == (self.type == 'githubApi') && has(self.postgres) == (self.type == 'postgres')",message="Protocol settings must match rule type."
// +kubebuilder:validation:XValidation:rule="has(self.targetIdentity) == (self.type == 'session_access')",message="Only session_access requires a target Identity."
type Rule struct {
	// Type selects the consumer that handles this rule.
	// +kubebuilder:validation:Enum=kubernetes_role_binding;kubernetes_cluster_role_binding;egress;action_auto_approve;session_inbox_access;session_access;environment;storage_pool;gitSmartHttp;githubApi;postgres
	Type string `json:"type"`
	// Role names the Role or ClusterRole to bind; the named object must already exist.
	Role *RoleRef `json:"role,omitempty"`
	// Namespaces names the target namespaces explicitly, never by selection; labeling a namespace grants nothing.
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	Namespaces []string `json:"namespaces,omitempty"`
	// ClusterRole names the ClusterRole bound cluster-wide.
	// +kubebuilder:validation:MinLength=1
	ClusterRole string `json:"clusterRole,omitempty"`
	// Hosts lists exact lowercase hostnames, `*.` subdomains, or `*` for any public destination. Blanket rules do
	// not bypass authentication, bindings, method/path checks or address filtering.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=256
	// +kubebuilder:validation:items:MaxLength=256
	// +kubebuilder:validation:items:Pattern=`^(\*|(\*\.)?[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*)$`
	Hosts []string `json:"hosts,omitempty"`
	// Methods lists admitted HTTP methods; omitted means any method.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:Enum=GET;HEAD;POST;PUT;PATCH;DELETE;OPTIONS;CONNECT;TRACE
	Methods []string `json:"methods,omitempty"`
	// Paths lists path patterns as the proxy matches them; omitted means any path.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	Paths []string `json:"paths,omitempty"`
	// CredentialRef names the EgressCredential that this rule lets a subject present, in the same namespace.
	CredentialRef *CredentialRef `json:"credentialRef,omitempty"`
	// ClusterInternal lifts private-address refusal for this rule's hosts only, never for loopback or link-local.
	ClusterInternal bool `json:"clusterInternal,omitempty"`
	// Policy configures the Action evaluator for an auto-approval rule.
	Policy *ActionPolicy `json:"policy,omitempty"`
	// Operations lists the allowed operations. A storage_pool rule permits only read, across all pools.
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=3
	// +kubebuilder:validation:items:Enum=send_message;resume;bind_session;read;control;create
	Operations []string `json:"operations,omitempty"`
	// Targets names the Sandboxes whose Session inboxes a session_inbox_access rule covers.
	Targets *SandboxTargets `json:"targets,omitempty"`
	// Environments lists what an environment rule covers: a Sandbox matching every field of at least
	// one selector.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=256
	Environments []EnvironmentSelector `json:"environments,omitempty"`
	// GitSmartHTTP checks Git operations at an HTTPS clone URL.
	GitSmartHTTP *GitSmartHTTPRule `json:"gitSmartHttp,omitempty"`
	// GitHubAPI checks GitHub REST operations against a repository.
	GitHubAPI *GitHubAPIRule `json:"githubApi,omitempty"`
	// Postgres admits a specific PostgreSQL endpoint, database and login role.
	Postgres *PostgresRule `json:"postgres,omitempty"`
	// TargetIdentity pins session_access to one execution Identity incarnation.
	TargetIdentity *SessionIdentity `json:"targetIdentity,omitempty"`
}

type SessionIdentity struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name,omitempty"`
	// +kubebuilder:validation:Format=uuid
	UID string `json:"uid"`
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
	// +kubebuilder:validation:items:Enum=create;forcePush;delete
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
// +kubebuilder:validation:XValidation:rule="!(has(self.create) && self.create || has(self.append) && self.append || has(self.unstack) && self.unstack) || has(self.memberPullRequests)",message="Stack writes require memberPullRequests."
type GitHubStackRule struct {
	Unstack            bool                       `json:"unstack,omitempty"`
	Read               bool                       `json:"read,omitempty"`
	Create             bool                       `json:"create,omitempty"`
	Append             bool                       `json:"append,omitempty"`
	MemberPullRequests *GitHubStackMemberSelector `json:"memberPullRequests,omitempty"`
}

type GitHubStackMemberSelector struct {
	// +kubebuilder:validation:Enum=credentialPrincipal
	Author string `json:"author"`
	// +kubebuilder:validation:MinItems=1
	HeadRefs []string `json:"headRefs"`
}

type GitHubPullRequestRule struct {
	Read   bool            `json:"read,omitempty"`
	Create *GitHubPRCreate `json:"create,omitempty"`
	Edit   *GitHubPRAuthor `json:"edit,omitempty"`
	Close  *GitHubPRAuthor `json:"close,omitempty"`
}

type GitHubPRCreate struct {
	// +kubebuilder:validation:MinItems=1
	HeadRefs []string `json:"headRefs"`
}

type GitHubPRAuthor struct {
	// +kubebuilder:validation:Enum=credentialPrincipal
	Author string `json:"author"`
}

// SandboxTargets names Sandboxes in the PolicySet's namespace by name, by inbox tag, or all of them. The fields
// combine additively.
// +kubebuilder:validation:XValidation:rule="has(self.sandboxes) || has(self.inboxTags) || (has(self.allSandboxes) && self.allSandboxes)",message="Name a Sandbox or an inbox tag, or set allSandboxes."
type SandboxTargets struct {
	// Sandboxes may include multiple UID-only targets without names.
	// +listType=atomic
	// +kubebuilder:validation:MinItems=1
	Sandboxes []SandboxTarget `json:"sandboxes,omitempty"`
	// AllSandboxes covers every Sandbox in the namespace, including ones created later.
	AllSandboxes bool `json:"allSandboxes,omitempty"`
	// InboxTags covers every Sandbox in the namespace whose `spec.inboxTags` holds one of these when the rule is
	// checked.
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=63
	InboxTags []string `json:"inboxTags,omitempty"`
}

// SandboxTarget requires a UID. A supplied name must also match.
// +kubebuilder:validation:XValidation:rule="has(self.uid)",message="Specify a Sandbox UID."
type SandboxTarget struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name,omitempty"`
	// UID pins the target to one incarnation of the Sandbox.
	// +kubebuilder:validation:Format=uuid
	UID string `json:"uid,omitempty"`
}

// EnvironmentSelector matches a Sandbox when every field it names matches. Rules match when any
// one of their selectors matches.
// +kubebuilder:validation:XValidation:rule="has(self.sandbox) || has(self.boundIdentity)",message="Name a Sandbox or a bound Identity."
type EnvironmentSelector struct {
	// Sandbox matches one Sandbox by UID.
	Sandbox *SandboxTarget `json:"sandbox,omitempty"`
	// BoundIdentity matches a Sandbox whose spec.identity names this Identity when the rule is checked.
	BoundIdentity *BoundIdentitySelector `json:"boundIdentity,omitempty"`
}

// BoundIdentitySelector selects a specific Identity or the rule's subject.
// +kubebuilder:validation:XValidation:rule="(has(self.name) || has(self.uid)) != (has(self.self) && self.self)",message="Specify an Identity or self, exclusively."
type BoundIdentitySelector struct {
	// Name is the exact name of the Sandbox's bound Identity.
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
	Name string `json:"name"`
	// UID pins the referenced record. An omitted UID is a name lookup at admission.
	UID string `json:"uid,omitempty"`
}

// +kubebuilder:validation:MinItems=1
// +kubebuilder:validation:items:MinLength=1
type ActionNames []string

// ActionPolicy selects an Action evaluator and its inputs.
// +kubebuilder:validation:XValidation:rule="self.type == 'exact_actions' ? (!has(self.schema) && !has(self.owner) && !has(self.repository) && !has(self.entities)) : self.type == 'argument_schema' ? (has(self.schema) && !has(self.owner) && !has(self.repository) && !has(self.entities)) : self.type == 'github_repository' ? (!has(self.schema) && has(self.owner) && has(self.repository) && !has(self.entities)) : self.type == 'github_public_repository' ? (!has(self.schema) && !has(self.owner) && !has(self.repository) && !has(self.entities)) : !has(self.schema) && !has(self.owner) && !has(self.repository) && has(self.entities)",message="Action policy fields must match type."
type ActionPolicy struct {
	// Type selects how the evaluator matches an Action request.
	// +kubebuilder:validation:Enum=exact_actions;argument_schema;github_repository;github_public_repository;home_assistant_entity_control
	Type string `json:"type"`
	// Actions lists Action names by ActionGroup key; the policy matches only these.
	// +kubebuilder:validation:MinProperties=1
	Actions map[string]ActionNames `json:"actions"`
	// Schema is a plain JSON Schema over the arguments; properties alone never implies presence, so use required.
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Type=object
	Schema *runtime.RawExtension `json:"schema,omitempty"`
	// Owner is the GitHub repository owner.
	// +kubebuilder:validation:MinLength=1
	Owner string `json:"owner,omitempty"`
	// Repository is the GitHub repository name.
	// +kubebuilder:validation:MinLength=1
	Repository string `json:"repository,omitempty"`
	// Entities maps Home Assistant entity ids to the services allowed for each.
	// +kubebuilder:validation:MinProperties=1
	Entities map[string]ActionNames `json:"entities,omitempty"`
	// ExecutionProfileID matches the resolved profile ID. Null or omission matches only unprofiled requests.
	// +nullable
	// +kubebuilder:validation:MaxLength=200
	// +kubebuilder:validation:Pattern=`^[a-z][a-z0-9_-]*$`
	ExecutionProfileID *string `json:"executionProfileId,omitempty"`
}

// IdentityRef names an Identity in the binding's namespace.
// +kubebuilder:validation:XValidation:rule="has(self.name) || has(self.uid)",message="Specify a UID or legacy name."
type IdentityRef struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name,omitempty"`
	// UID pins the referenced record. An omitted UID is a name lookup at admission.
	UID string `json:"uid,omitempty"`
}

// Subject is the exclusive recipient of the binding.
// +kubebuilder:validation:XValidation:rule="has(self.allIdentities) ? self.allIdentities && !has(self.identity) && !has(self.namespace) && !has(self.name) : has(self.identity) ? !has(self.namespace) && !has(self.name) : has(self.namespace) && has(self.name)",message="Specify only one of a ServiceAccount (namespace and name), an Identity or allIdentities: true."
type Subject struct {
	// +kubebuilder:validation:MinLength=1
	Namespace string `json:"namespace,omitempty"`
	// +kubebuilder:validation:MinLength=1
	Name     string       `json:"name,omitempty"`
	Identity *IdentityRef `json:"identity,omitempty"`
	// AllIdentities grants to every live Identity, including future ones.
	AllIdentities bool `json:"allIdentities,omitempty"`
}

// SetReference identifies a set by UID. Name is retained for authoring and diagnostics.
// +kubebuilder:validation:XValidation:rule="has(self.name) || has(self.uid)",message="Specify a UID or legacy name."
type SetReference struct {
	Name string `json:"name,omitempty"`
	UID  string `json:"uid,omitempty"`
}
