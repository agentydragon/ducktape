package v1alpha1

import "k8s.io/apimachinery/pkg/runtime"

// Grant mirrors the permission oneof. Each item keeps its original position.
// +kubebuilder:validation:XValidation:rule="[has(self.http), has(self.git), has(self.github), has(self.postgres), has(self.session), has(self.environment), has(self.volume), has(self.autoApprove), has(self.readStoragePoolInventory), has(self.llmRoute), has(self.admin)].filter(p, p).size() == 1",message="Select exactly one variant."
type Grant struct {
	HTTP                     *HTTPAccess        `json:"http,omitempty"`
	Git                      *GitAccess         `json:"git,omitempty"`
	GitHub                   *GitHubAccess      `json:"github,omitempty"`
	Postgres                 *PostgresAccess    `json:"postgres,omitempty"`
	Session                  *SessionAccess     `json:"session,omitempty"`
	Environment              *EnvironmentAccess `json:"environment,omitempty"`
	Volume                   *VolumeAccess      `json:"volume,omitempty"`
	AutoApprove              *ActionApproval    `json:"autoApprove,omitempty"`
	ReadStoragePoolInventory *Marker            `json:"readStoragePoolInventory,omitempty"`
	LLMRoute                 *LLMRouteAccess    `json:"llmRoute,omitempty"`
	Admin                    *AdminAccess       `json:"admin,omitempty"`
}

// VolumeAccess lets the subject create or delete its own Volumes in exact storage pools.
type VolumeAccess struct {
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=2
	// +kubebuilder:validation:items:Enum=OPERATION_CREATE;OPERATION_DELETE
	Operations []string `json:"operations"`
	// PoolUIDs pins the backend UIDs, not the names or Kubernetes UIDs of StoragePool objects.
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:Pattern=`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`
	PoolUIDs []string `json:"poolUids"`
}

// LLMRouteAccess lets its holder call these LLM routes through LLM ingress.
type LLMRouteAccess struct {
	// Names lists exact route IDs, as LiteLLM names them, such as `basalt/oai-chat/<model>`.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=256
	// +listType=set
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=256
	// +kubebuilder:validation:items:Pattern=`^[^\s]+$`
	Names []string `json:"names"`
}

// AdminAccess gives its holder the Action Service permissions of the named services.
type AdminAccess struct {
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=7
	// +listType=set
	Services []AdminService `json:"services"`
}

// +kubebuilder:validation:Enum=SERVICE_ENVIRONMENTS;SERVICE_SESSIONS;SERVICE_HISTORY;SERVICE_THREADS;SERVICE_ACTIONS;SERVICE_POLICY;SERVICE_EGRESS
type AdminService string

// Marker selects a permission or evaluator with no additional parameters.
type Marker struct{}

// +kubebuilder:validation:XValidation:rule="!has(self.hosts) || !self.hosts.exists(h, h == '*') || (!has(self.credentialRef) && (!has(self.clusterInternal) || !self.clusterInternal))",message="A blanket host rule cannot set clusterInternal or credentialRef."
type HTTPAccess struct {
	// Hosts lists exact lowercase hostnames, `*.` subdomains, or `*` for any public destination. Blanket rules do
	// not bypass authentication, bindings, method/path checks or address filtering.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=256
	// +kubebuilder:validation:items:MaxLength=256
	// +kubebuilder:validation:items:Pattern=`^(\*|(\*\.)?[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*)$`
	Hosts []string `json:"hosts"`
	// Methods lists admitted HTTP methods; omitted means any method.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:Pattern=`^[!#$%&'*+.^_\x60|~0-9a-zA-Z-]+$`
	Methods []string `json:"methods,omitempty"`
	// Paths lists path patterns as the proxy matches them; omitted means any path.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	Paths []string `json:"paths,omitempty"`
	// CredentialRef names the EgressCredential that this rule lets a subject present, in the same namespace.
	CredentialRef *CredentialRef `json:"credentialRef,omitempty"`
	// ClusterInternal lifts private-address refusal for this rule's hosts only, never for loopback or link-local.
	ClusterInternal bool `json:"clusterInternal,omitempty"`
}

type GitAccess struct {
	CredentialRef CredentialRef    `json:"credentialRef"`
	Repository    GitSmartHTTPRule `json:"repository"`
}

type GitHubAccess struct {
	CredentialRef CredentialRef `json:"credentialRef"`
	Repository    GitHubAPIRule `json:"repository"`
}

type PostgresAccess struct {
	CredentialRef CredentialRef `json:"credentialRef"`
	Endpoint      PostgresRule  `json:"endpoint"`
}

// +kubebuilder:validation:XValidation:rule="!has(self.targetIdentity.self) || !self.targetIdentity.self || self.operations == ['OPERATION_CREATE']",message="A self target takes only OPERATION_CREATE: an Identity already reads, controls and messages its own Sessions."
type SessionAccess struct {
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=4
	// +kubebuilder:validation:items:Enum=OPERATION_READ;OPERATION_CONTROL;OPERATION_CREATE;OPERATION_SEND_INBOX_MESSAGE
	Operations     []string        `json:"operations"`
	TargetIdentity SessionIdentity `json:"targetIdentity"`
}

// +kubebuilder:validation:XValidation:rule="!self.operations.exists(o, o == 'OPERATION_BIND_SESSION') || self.environments.all(e, !has(e.environment) || has(e.boundIdentity))",message="Binding a named Environment requires its bound Identity."
// +kubebuilder:validation:XValidation:rule="!self.operations.exists(o, o == 'OPERATION_CREATE') || self.environments.all(e, !has(e.environment) && has(e.boundIdentity) && has(e.boundIdentity.self) && e.boundIdentity.self)",message="Creating an Environment requires only boundIdentity.self."
type EnvironmentAccess struct {
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=7
	// +kubebuilder:validation:items:Enum=OPERATION_READ;OPERATION_RESUME;OPERATION_BIND_SESSION;OPERATION_SUSPEND;OPERATION_CONFIGURE;OPERATION_CREATE;OPERATION_DELETE
	Operations []string `json:"operations"`
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=256
	Environments []EnvironmentSelector `json:"environments"`
}

// +kubebuilder:validation:XValidation:rule="[has(self.exactActions), has(self.argumentSchema), has(self.githubRepository), has(self.githubPublicRepository), has(self.homeAssistantEntityControl)].filter(p, p).size() == 1",message="Select exactly one variant."
// +kubebuilder:validation:XValidation:rule="has(self.actions)",message="Every evaluator requires actions."
type ActionApproval struct {
	// +kubebuilder:validation:MinProperties=1
	Actions map[string]ActionGroupNames `json:"actions,omitempty"`
	// ExecutionProfileID scopes listed Actions to the resolved profile ID. Null or omission matches only unprofiled requests.
	// +nullable
	// +kubebuilder:validation:MaxLength=200
	// +kubebuilder:validation:Pattern=`^[a-z][a-z0-9_-]*$`
	ExecutionProfileID *string `json:"executionProfileId,omitempty"`

	ExactActions *Marker `json:"exactActions,omitempty"`
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Type=object
	ArgumentSchema             *runtime.RawExtension `json:"argumentSchema,omitempty"`
	GitHubRepository           *RepositoryScope      `json:"githubRepository,omitempty"`
	GitHubPublicRepository     *Marker               `json:"githubPublicRepository,omitempty"`
	HomeAssistantEntityControl *EntityControl        `json:"homeAssistantEntityControl,omitempty"`
}

type RepositoryScope struct {
	// +kubebuilder:validation:MinLength=1
	Owner string `json:"owner"`
	// +kubebuilder:validation:MinLength=1
	Repository string `json:"repository"`
}

type ActionGroupNames struct {
	Names ActionNames `json:"names"`
}

type EntityServices struct {
	Services ActionNames `json:"services"`
}

type EntityControl struct {
	// +kubebuilder:validation:MinProperties=1
	Entities map[string]EntityServices `json:"entities"`
}
