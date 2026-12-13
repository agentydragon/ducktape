// Package v1alpha1 defines Agentplane's v1alpha1 policy, identity and Kubernetes account Kubernetes API.
//
// +kubebuilder:object:generate=true
// +groupName=agentplane.allegedly.works
package v1alpha1

import (
	"regexp"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
)

// The proto tags on resource fields are stable field numbers for the generated PolicyService
// protobuf schema. Do not reuse or renumber them when changing the Kubernetes API.
type RoleRef struct {
	// +kubebuilder:validation:Enum=Role;ClusterRole
	Kind string `json:"kind" proto:"1"`
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name" proto:"2"`
}

// Rule is shared by policy consumers; each consumer handles its own Type.
// +kubebuilder:validation:XValidation:rule="!has(self.hosts) || !self.hosts.exists(h, h == '*') || (!has(self.credentialRef) && (!has(self.clusterInternal) || !self.clusterInternal))",message="A blanket host rule cannot set clusterInternal or credentialRef."
// +kubebuilder:validation:XValidation:rule="self.type == 'kubernetes_role_binding' ? (has(self.role) && has(self.namespaces) && !has(self.clusterRole) && !has(self.hosts) && !has(self.methods) && !has(self.paths) && !has(self.clusterInternal) && !has(self.credentialRef) && !has(self.policy) && !has(self.targets) && !has(self.environments)) : self.type == 'kubernetes_cluster_role_binding' ? (has(self.clusterRole) && !has(self.role) && !has(self.namespaces) && !has(self.hosts) && !has(self.methods) && !has(self.paths) && !has(self.clusterInternal) && !has(self.credentialRef) && !has(self.policy) && !has(self.targets) && !has(self.environments)) : self.type in ['gitSmartHttp', 'githubApi', 'postgres'] ? (has(self.credentialRef) && !has(self.hosts) && !has(self.methods) && !has(self.paths) && !has(self.clusterInternal) && !has(self.role) && !has(self.clusterRole) && !has(self.namespaces) && !has(self.policy) && !has(self.targets) && !has(self.environments)) : self.type == 'egress' ? (has(self.hosts) && !has(self.role) && !has(self.namespaces) && !has(self.clusterRole) && !has(self.policy) && !has(self.targets) && !has(self.environments)) : (self.type in ['session_inbox_access', 'session_access', 'environment']) ? (!has(self.role) && !has(self.namespaces) && !has(self.clusterRole) && !has(self.hosts) && !has(self.methods) && !has(self.paths) && !has(self.clusterInternal) && !has(self.credentialRef) && !has(self.policy)) : has(self.policy) && !has(self.role) && !has(self.namespaces) && !has(self.clusterRole) && !has(self.hosts) && !has(self.methods) && !has(self.paths) && !has(self.clusterInternal) && !has(self.credentialRef) && !has(self.targets) && !has(self.environments)",message="Rule fields must match type."
// +kubebuilder:validation:XValidation:rule="self.type == 'session_access' ? (has(self.operations) && !has(self.targets) && !has(self.environments) && self.operations.all(o, o in ['read','control','create'])) : self.type == 'session_inbox_access' ? (has(self.operations) && has(self.targets) && !has(self.environments) && self.operations.all(o, o == 'send_message')) : self.type == 'environment' ? (has(self.operations) && has(self.environments) && !has(self.targets) && self.operations.all(o, o == 'read' || o == 'resume' || o == 'bind_session')) : (!has(self.operations) && !has(self.targets) && !has(self.environments))",message="Rule fields must match type."
// +kubebuilder:validation:XValidation:rule="self.type != 'environment' || !self.operations.exists(o, o == 'bind_session') || self.environments.all(e, !has(e.sandbox) || has(e.boundIdentity))",message="bind_session on a named Sandbox must name its bound Identity."
// +kubebuilder:validation:XValidation:rule="has(self.gitSmartHttp) == (self.type == 'gitSmartHttp') && has(self.githubApi) == (self.type == 'githubApi') && has(self.postgres) == (self.type == 'postgres')",message="Protocol settings must match rule type."
// +kubebuilder:validation:XValidation:rule="has(self.targetIdentity) == (self.type == 'session_access')",message="Only session_access requires a target Identity."
type Rule struct {
	// Type selects the consumer that handles this rule.
	// +kubebuilder:validation:Enum=kubernetes_role_binding;kubernetes_cluster_role_binding;egress;action_auto_approve;session_inbox_access;session_access;environment;gitSmartHttp;githubApi;postgres
	Type string `json:"type" proto:"1"`
	// Role names the Role or ClusterRole to bind; the named object must already exist.
	Role *RoleRef `json:"role,omitempty" proto:"2"`
	// Namespaces names the target namespaces explicitly, never by selection; labeling a namespace grants nothing.
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	Namespaces []string `json:"namespaces,omitempty" proto:"3"`
	// ClusterRole names the ClusterRole bound cluster-wide.
	// +kubebuilder:validation:MinLength=1
	ClusterRole string `json:"clusterRole,omitempty" proto:"4"`
	// Hosts lists exact lowercase hostnames, `*.` subdomains, or `*` for any public destination. Blanket rules do
	// not bypass authentication, bindings, method/path checks or address filtering.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=256
	// +kubebuilder:validation:items:MaxLength=256
	// +kubebuilder:validation:items:Pattern=`^(\*|(\*\.)?[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*)$`
	Hosts []string `json:"hosts,omitempty" proto:"5"`
	// Methods lists admitted HTTP methods; omitted means any method.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:Enum=GET;HEAD;POST;PUT;PATCH;DELETE;OPTIONS;CONNECT;TRACE
	Methods []string `json:"methods,omitempty" proto:"6"`
	// Paths lists path patterns as the proxy matches them; omitted means any path.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	Paths []string `json:"paths,omitempty" proto:"7"`
	// CredentialRef names the EgressCredential that this rule lets a subject present, in the same namespace.
	CredentialRef *CredentialRef `json:"credentialRef,omitempty" proto:"8"`
	// ClusterInternal lifts private-address refusal for this rule's hosts only, never for loopback or link-local.
	ClusterInternal bool `json:"clusterInternal,omitempty" proto:"9"`
	// Policy configures the Action evaluator for an auto-approval rule.
	Policy *ActionPolicy `json:"policy,omitempty" proto:"10"`
	// Operations lists what a session_access, session_inbox_access or environment rule allows on its targets.
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=3
	// +kubebuilder:validation:items:Enum=send_message;resume;bind_session;read;control;create
	Operations []string `json:"operations,omitempty" proto:"11"`
	// Targets names the Sandboxes whose Session inboxes a session_inbox_access rule covers.
	Targets *SandboxTargets `json:"targets,omitempty" proto:"12"`
	// Environments lists what an environment rule covers: a Sandbox matching every field of at least
	// one selector.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=256
	Environments []EnvironmentSelector `json:"environments,omitempty" proto:"13"`
	// GitSmartHTTP checks Git operations at an HTTPS clone URL.
	GitSmartHTTP *GitSmartHTTPRule `json:"gitSmartHttp,omitempty" proto:"14"`
	// GitHubAPI checks GitHub REST operations against a repository.
	GitHubAPI *GitHubAPIRule `json:"githubApi,omitempty" proto:"15"`
	// Postgres admits a specific PostgreSQL endpoint, database and login role.
	Postgres *PostgresRule `json:"postgres,omitempty" proto:"16"`
	// TargetIdentity pins session_access to one execution Identity incarnation.
	TargetIdentity *SessionIdentity `json:"targetIdentity,omitempty" proto:"17"`
}

type SessionIdentity struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name" proto:"1"`
	// +kubebuilder:validation:Format=uuid
	UID types.UID `json:"uid" proto:"2"`
}

type PostgresRule struct {
	// Host is the exact lower-case DNS name presented by PostgreSQL TLS SNI.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)(\.([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?))*$`
	Host string `json:"host" proto:"1"`
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port" proto:"2"`
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=63
	Databases []string `json:"databases" proto:"3"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Username        string `json:"username" proto:"4"`
	ClusterInternal bool   `json:"clusterInternal,omitempty" proto:"5"`
}

type GitSmartHTTPRule struct {
	// +kubebuilder:validation:MinLength=1
	RepositoryURL string        `json:"repositoryUrl" proto:"1"`
	Fetch         bool          `json:"fetch,omitempty" proto:"2"`
	Push          []GitPushRule `json:"push,omitempty" proto:"3"`
}

type GitPushRule struct {
	// +kubebuilder:validation:MinLength=1
	Refs string `json:"refs" proto:"1"`
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:Enum=create;forcePush;delete
	Operations []string `json:"operations" proto:"2"`
}

type GitHubAPIRule struct {
	APIBaseURL string `json:"apiBaseUrl,omitempty" proto:"1"`
	// +kubebuilder:validation:MinLength=1
	Repository   string                 `json:"repository" proto:"2"`
	PullRequests *GitHubPullRequestRule `json:"pullRequests,omitempty" proto:"3"`
	// CredentialPrincipalID is the GitHub account ID of the credential named by this rule.
	// +kubebuilder:validation:Pattern=`^[1-9][0-9]*$`
	CredentialPrincipalID string           `json:"credentialPrincipalId,omitempty" proto:"4"`
	Stacks                *GitHubStackRule `json:"stacks,omitempty" proto:"5"`
}

// GitHubStackRule grants native stack operations. Writes require the credential principal
// to have authored every member PR and each head to be a matching branch in the repository.
// +kubebuilder:validation:XValidation:rule="!(has(self.create) && self.create || has(self.append) && self.append || has(self.unstack) && self.unstack) || has(self.memberPullRequests)",message="Stack writes require memberPullRequests."
type GitHubStackRule struct {
	Unstack            bool                       `json:"unstack,omitempty" proto:"6"`
	Read               bool                       `json:"read,omitempty" proto:"1"`
	Create             bool                       `json:"create,omitempty" proto:"2"`
	Append             bool                       `json:"append,omitempty" proto:"3"`
	MemberPullRequests *GitHubStackMemberSelector `json:"memberPullRequests,omitempty" proto:"5"`
}

type GitHubStackMemberSelector struct {
	// +kubebuilder:validation:Enum=credentialPrincipal
	Author string `json:"author" proto:"1"`
	// +kubebuilder:validation:MinItems=1
	HeadRefs []string `json:"headRefs" proto:"2"`
}

type GitHubPullRequestRule struct {
	Read   bool            `json:"read,omitempty" proto:"1"`
	Create *GitHubPRCreate `json:"create,omitempty" proto:"2"`
	Edit   *GitHubPRAuthor `json:"edit,omitempty" proto:"3"`
	Close  *GitHubPRAuthor `json:"close,omitempty" proto:"4"`
}

type GitHubPRCreate struct {
	// +kubebuilder:validation:MinItems=1
	HeadRefs []string `json:"headRefs" proto:"1"`
}

type GitHubPRAuthor struct {
	// +kubebuilder:validation:Enum=credentialPrincipal
	Author string `json:"author" proto:"1"`
}

// SandboxTargets names Sandboxes in the PolicySet's namespace by name, by inbox tag, or all of them. The fields
// combine additively.
// +kubebuilder:validation:XValidation:rule="has(self.sandboxes) || has(self.inboxTags) || (has(self.allSandboxes) && self.allSandboxes)",message="Name a Sandbox or an inbox tag, or set allSandboxes."
type SandboxTargets struct {
	// Sandboxes names Sandboxes directly.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MinItems=1
	Sandboxes []SandboxTarget `json:"sandboxes,omitempty" proto:"1"`
	// AllSandboxes covers every Sandbox in the namespace, including ones created later.
	AllSandboxes bool `json:"allSandboxes,omitempty" proto:"2"`
	// InboxTags covers every Sandbox in the namespace whose `spec.inboxTags` holds one of these when the rule is
	// checked.
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=63
	InboxTags []string `json:"inboxTags,omitempty" proto:"3"`
}

// SandboxTarget is one Sandbox by name. Without a UID it also covers a deleted and recreated
// Sandbox of that name; with one, only that incarnation.
type SandboxTarget struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name" proto:"1"`
	// UID pins the target to one incarnation of the Sandbox.
	// +kubebuilder:validation:Format=uuid
	UID types.UID `json:"uid,omitempty" proto:"2"`
}

// EnvironmentSelector matches a Sandbox when every field it names matches. Rules match when any
// one of their selectors matches.
// +kubebuilder:validation:XValidation:rule="has(self.sandbox) || has(self.boundIdentity)",message="Name a Sandbox or a bound Identity."
type EnvironmentSelector struct {
	// Sandbox matches one Sandbox by name, optionally pinned to one incarnation by UID.
	Sandbox *SandboxTarget `json:"sandbox,omitempty" proto:"1"`
	// BoundIdentity matches a Sandbox whose spec.identity names this Identity when the rule is checked.
	BoundIdentity *BoundIdentitySelector `json:"boundIdentity,omitempty" proto:"2"`
}

// BoundIdentitySelector matches a Sandbox bound to one named Identity or to the rule's subject.
// +kubebuilder:validation:XValidation:rule="has(self.name) != (has(self.self) && self.self)",message="Set exactly one of name or self."
// +kubebuilder:validation:XValidation:rule="!has(self.uid) || has(self.name)",message="Only a named bound Identity may specify a UID."
type BoundIdentitySelector struct {
	// Name is the exact name of the Sandbox's bound Identity.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name,omitempty" proto:"1"`
	// Self names the Identity of the binding's subject, resolved for each lookup.
	Self bool `json:"self,omitempty" proto:"2"`
	// UID pins a named Identity at admission. Self uses the authenticated subject UID.
	// +kubebuilder:validation:Format=uuid
	UID string `json:"uid,omitempty" proto:"3"`
}

// CredentialRef names an EgressCredential in the PolicySet's namespace.
type CredentialRef struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name" proto:"1"`
	// UID pins the referenced record. An omitted UID is a name lookup at admission.
	UID string `json:"uid,omitempty" proto:"2"`
}

// MatchesUID reports whether a reference pins this live object.
func MatchesUID(pin, live string) bool {
	return pin != "" && pin != "00000000-0000-0000-0000-000000000000" && pin == live
}

// UnresolvedCredentialUID marks a reference whose credential was absent when it was resolved.
const UnresolvedCredentialUID = "00000000-0000-0000-0000-000000000000"

// +kubebuilder:validation:MinItems=1
// +kubebuilder:validation:items:MinLength=1
type ActionNames []string

// ActionPolicy selects an Action evaluator and its inputs.
// +kubebuilder:validation:XValidation:rule="self.type == 'exact_actions' ? (!has(self.schema) && !has(self.owner) && !has(self.repository) && !has(self.entities)) : self.type == 'argument_schema' ? (has(self.schema) && !has(self.owner) && !has(self.repository) && !has(self.entities)) : self.type == 'github_repository' ? (!has(self.schema) && has(self.owner) && has(self.repository) && !has(self.entities)) : self.type == 'github_public_repository' ? (!has(self.schema) && !has(self.owner) && !has(self.repository) && !has(self.entities)) : !has(self.schema) && !has(self.owner) && !has(self.repository) && has(self.entities)",message="Action policy fields must match type."
type ActionPolicy struct {
	// Type selects how the evaluator matches an Action request.
	// +kubebuilder:validation:Enum=exact_actions;argument_schema;github_repository;github_public_repository;home_assistant_entity_control
	Type string `json:"type" proto:"1"`
	// Actions lists Action names by ActionGroup key; the policy matches only these.
	// +kubebuilder:validation:MinProperties=1
	Actions map[string]ActionNames `json:"actions" proto:"2"`
	// Schema is a plain JSON Schema over the arguments; properties alone never implies presence, so use required.
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Type=object
	Schema *runtime.RawExtension `json:"schema,omitempty" proto:"3"`
	// Owner is the GitHub repository owner.
	// +kubebuilder:validation:MinLength=1
	Owner string `json:"owner,omitempty" proto:"4"`
	// Repository is the GitHub repository name.
	// +kubebuilder:validation:MinLength=1
	Repository string `json:"repository,omitempty" proto:"5"`
	// Entities maps Home Assistant entity ids to the services allowed for each.
	// +kubebuilder:validation:MinProperties=1
	Entities map[string]ActionNames `json:"entities,omitempty" proto:"6"`
	// ExecutionProfileID matches the resolved profile ID. Null or omission matches only unprofiled requests.
	// +nullable
	// +kubebuilder:validation:MaxLength=200
	// +kubebuilder:validation:Pattern=`^[a-z][a-z0-9_-]*$`
	ExecutionProfileID *string `json:"executionProfileId,omitempty" proto:"7"`
}

const ActionAutoApproveRuleType = "action_auto_approve"

var executionProfileIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,199}$`)

func (p *ActionPolicy) ValidExecutionProfileID() bool {
	return p.ExecutionProfileID == nil || executionProfileIDPattern.MatchString(*p.ExecutionProfileID)
}

// PolicySetSpec contains the reusable policy rules.
type PolicySetSpec struct {
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=256
	Rules []Rule `json:"rules" proto:"1"`
}

type Status struct {
	// Each reader applies only its own condition type with its own field manager.
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty" proto:"1"`
	// The roles this binding's Kubernetes rules name that do not exist. The Policy Controller writes
	// it with KubernetesReady and binds each role once it appears.
	// +listType=atomic
	MissingRoles []MissingRole `json:"missingRoles,omitempty" proto:"2"`
}

// MissingRole is a role a Kubernetes rule names that does not exist.
type MissingRole struct {
	// The Role's namespace; empty for a ClusterRole.
	Namespace string `json:"namespace,omitempty" proto:"1"`
	// +kubebuilder:validation:Enum=Role;ClusterRole
	Kind string `json:"kind" proto:"2"`
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name" proto:"3"`
}

// +genclient
// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Namespaced,path=policysets,singular=policyset
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"
type PolicySet struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              PolicySetSpec `json:"spec"`
}

// +kubebuilder:object:root=true
type PolicySetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PolicySet `json:"items"`
}

type ServiceAccountRef struct {
	// +kubebuilder:validation:MinLength=1
	Namespace string `json:"namespace"`
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// IdentityRef names an Identity in the binding's namespace.
type IdentityRef struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name" proto:"1"`
	// UID pins the referenced record. An omitted UID is a name lookup at admission.
	UID string `json:"uid,omitempty" proto:"2"`
}

// Subject is who a binding grants to: a ServiceAccount by namespace and name, or an Identity
// in the binding's namespace.
// +kubebuilder:validation:XValidation:rule="has(self.identity) ? !has(self.namespace) && !has(self.name) : has(self.namespace) && has(self.name)",message="Name either a ServiceAccount (namespace and name) or an identity."
type Subject struct {
	// +kubebuilder:validation:MinLength=1
	Namespace string `json:"namespace,omitempty" proto:"1"`
	// +kubebuilder:validation:MinLength=1
	Name     string       `json:"name,omitempty" proto:"2"`
	Identity *IdentityRef `json:"identity,omitempty" proto:"3"`
}

// SetReference identifies a set by UID. Name is retained for authoring and diagnostics.
type SetReference struct {
	Name string `json:"name" proto:"1"`
	UID  string `json:"uid,omitempty" proto:"2"`
}

type PolicyBindingSpec struct {
	// The subject this binding grants to. Native bindings also carry a ServiceAccount subject's UID so
	// that recreating a same-named account replaces the grant.
	Subject Subject `json:"subject" proto:"1"`
	// PolicySet names in this binding's namespace.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	// +required
	PolicySets []string `json:"policySets,omitempty" proto:"2,reserved"`
	// The Policy Controller deletes the binding at this instant. Do not set it on a GitOps-owned
	// binding, which GitOps would recreate.
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty" proto:"3"`
	// PolicySetUIDs records the incarnation of each named set. A missing target
	// stays unresolved until the binding is explicitly updated.
	PolicySetUIDs map[string]string `json:"policySetUids,omitempty" proto:"4,reserved"`
	PolicySetRefs []SetReference    `json:"policySetRefs,omitempty" proto:"5"`
}

// +genclient
// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Namespaced,path=policybindings,singular=policybinding
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Subject",type=string,JSONPath=".spec.subject.name"
// +kubebuilder:printcolumn:name="Expires",type=string,JSONPath=".spec.expiresAt"
// +kubebuilder:printcolumn:name="Kubernetes",type=string,JSONPath=".status.conditions[?(@.type==\"KubernetesReady\")].status"
// +kubebuilder:printcolumn:name="Environment",type=string,JSONPath=".status.conditions[?(@.type==\"EnvironmentReady\")].status"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"
type PolicyBinding struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              PolicyBindingSpec `json:"spec"`
	Status            Status            `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type PolicyBindingList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PolicyBinding `json:"items"`
}

// KubernetesRule is one native RBAC binding the Policy Controller provisions for a granted account.
// +kubebuilder:validation:XValidation:rule="self.type == 'role_binding' ? (has(self.role) && has(self.namespaces) && !has(self.clusterRole)) : (has(self.clusterRole) && !has(self.role) && !has(self.namespaces))",message="Rule fields must match type."
type KubernetesRule struct {
	// +kubebuilder:validation:Enum=role_binding;cluster_role_binding
	Type string `json:"type" proto:"1"`
	// Role names the Role or ClusterRole to bind in each namespace; the named object must already exist.
	Role *RoleRef `json:"role,omitempty" proto:"2"`
	// Namespaces names the target namespaces explicitly, never by selection; labeling a namespace grants nothing.
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	Namespaces []string `json:"namespaces,omitempty" proto:"3"`
	// ClusterRole names the ClusterRole bound cluster-wide.
	// +kubebuilder:validation:MinLength=1
	ClusterRole string `json:"clusterRole,omitempty" proto:"4"`
}

type KubernetesRoleSetSpec struct {
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=256
	Rules []KubernetesRule `json:"rules" proto:"1"`
}

// KubernetesRoleSet is a reusable, named set of Kubernetes RBAC rules that grants attach to ServiceAccounts.
// A set names no apiserver by design: the Policy Controller resolves its roles where each grant's ServiceAccount
// is, reporting any that do not exist there as missing.
type KubernetesRoleSet struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              KubernetesRoleSetSpec `json:"spec"`
}

// ServiceAccountTarget names a ServiceAccount by namespace and name.
// The account is on the apiserver the egress proxy and the Policy Controller themselves authenticate to: impersonation
// only works there. A named apiserver field is the intended extension for remote clusters, left out because no
// use case needs one yet, and additive when one does.
type ServiceAccountTarget struct {
	// +kubebuilder:validation:MinLength=1
	Namespace string `json:"namespace" proto:"2"`
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name" proto:"3"`
}

type ServiceAccountGrantSpec struct {
	ServiceAccount ServiceAccountTarget `json:"serviceAccount" proto:"1"`
	// RoleSets names KubernetesRoleSets in this grant's namespace. Grants on one ServiceAccount combine additively.
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	// +required
	RoleSets []string `json:"roleSets,omitempty" proto:"2,reserved"`
	// The Policy Controller deletes the grant at this instant. Do not set it on a GitOps-owned grant, which GitOps
	// would recreate.
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty" proto:"3"`
	// RoleSetUIDs pins the referenced KubernetesRoleSet records.
	RoleSetUIDs map[string]string `json:"roleSetUids,omitempty" proto:"4,reserved"`
	RoleSetRefs []SetReference    `json:"roleSetRefs,omitempty" proto:"5"`
}

type ServiceAccountGrantStatus struct {
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty" proto:"1"`
	// The roles this grant's role sets name that do not exist; each is bound once it appears.
	// +listType=atomic
	MissingRoles []MissingRole `json:"missingRoles,omitempty" proto:"2"`
}

// ServiceAccountGrant attaches KubernetesRoleSets to one ServiceAccount.
type ServiceAccountGrant struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ServiceAccountGrantSpec   `json:"spec"`
	Status            ServiceAccountGrantStatus `json:"status,omitempty"`
}

// The ServiceAccount is created on the apiserver the egress proxy and the Policy Controller themselves authenticate to: impersonation
// only works there. A named apiserver field is the intended extension for remote clusters, left out because no
// use case needs one yet, and additive when one does.
type ManagedServiceAccountSpec struct {
	// The Policy Controller deletes the account, and with it everything it owns, at this instant.
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty" proto:"2"`
}

// CreatedServiceAccount is the ServiceAccount incarnation the Policy Controller created.
type CreatedServiceAccount struct {
	// +kubebuilder:validation:MinLength=1
	Namespace string `json:"namespace" proto:"1"`
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name" proto:"2"`
	// +kubebuilder:validation:Format=uuid
	UID types.UID `json:"uid" proto:"3"`
}

type ManagedServiceAccountStatus struct {
	ServiceAccount *CreatedServiceAccount `json:"serviceAccount,omitempty" proto:"1"`
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty" proto:"2"`
}

// ManagedServiceAccount is a ServiceAccount Agentplane creates and deletes, holding the expiry and owner the
// ServiceAccount itself cannot carry across namespaces or apiservers.
type ManagedServiceAccount struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ManagedServiceAccountSpec   `json:"spec"`
	Status            ManagedServiceAccountStatus `json:"status,omitempty"`
}
