// Command actions is the Go Action Service, over the Action Service's PostgreSQL database. It serves Action,
// operator, linkage, Web Push and health APIs over gRPC. It runs the dispatch worker, which
// runs the Actions of the sandbox, orchestration_v1, session_delegation and MCP groups, refreshes linked OAuth tokens,
// pushes requests awaiting a Decision to operators' browsers when Web Push is configured, and keeps its policy index
// equal to the API server's.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/linkage_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/web_push/web_push_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/grpcgate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/informer"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/policies"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/linkage"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/mcpexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/push"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/migrations"
	orchestrationv1 "github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1"
	"github.com/agentydragon/ducktape/agentplane/action_service/sandbox"
	sessiondelegation "github.com/agentydragon/ducktape/agentplane/action_service/session_delegation"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/grpc/bearer"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/identity/operator"
	"github.com/agentydragon/ducktape/agentplane/kubeclient"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	policyworkload "github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/postgres/probes"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

const (
	// shutdownGrace bounds how long open calls may finish once the process is told to stop.
	shutdownGrace = 5 * time.Second
	// maxConnections and idleConnections size the pool: four kept and two more under load.
	maxConnections  = 6
	idleConnections = 4
)

// deps supplies the API server for policy watches and Kubernetes-backed executors, and the transport
// for browser push services.
type deps struct {
	Kube          *rest.Config
	PushTransport http.RoundTripper
}

func inClusterDeps(c config) (deps, error) {
	return runtimeDeps(c, func() (*rest.Config, error) { return kubeclient.Config("") })
}

func runtimeDeps(c config, loadKubernetes func() (*rest.Config, error)) (deps, error) {
	d := deps{PushTransport: observability.HTTPTransport(http.DefaultTransport)}
	if !c.needsKubernetes() {
		return d, nil
	}
	kubeConfig, err := loadKubernetes()
	if err != nil {
		return deps{}, err
	}
	// Kubernetes-backed execution retains server-side API Priority and Fairness throttling.
	kubeConfig.QPS = -1
	d.Kube = kubeConfig
	return d, nil
}

// needsKubernetes reports whether a configured executor needs a Kubernetes client. Workload SVIDs
// are always resolved through PolicyService, and service-only listeners need no Kubernetes reads.
func (c config) needsKubernetes() bool {
	if c.ActionGroups == nil {
		return false
	}
	for _, group := range c.ActionGroups.Groups() {
		switch group.Executor.(type) {
		case catalog.PodBinding:
			return true
		}
	}
	return false
}

// run serves on the configured address until ctx ends, authenticating workload and service SVIDs
// and reading the cluster's policy objects.
func run(ctx context.Context, c config) error {
	if err := migrate.Run(ctx, c.DatabaseURL, migrations.Up); err != nil {
		return fmt.Errorf("migrate Action Service database: %w", err)
	}
	cluster, err := inClusterDeps(c)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", c.RPC.ListenAddress)
	if err != nil {
		return err
	}
	defer listener.Close()
	return serve(ctx, c, cluster, listener)
}

func openDatabase(ctx context.Context, databaseURL string) (*sql.DB, error) {
	db, err := postgres.Open(ctx, databaseURL, maxConnections, idleConnections)
	if err != nil {
		return nil, fmt.Errorf("Action Service PostgreSQL unavailable: %w", err)
	}
	return db, nil
}

// executors routes each Action the catalog offers to the Executor of its group. An Action the catalog does not offer,
// or of a group no Executor runs, fails as unsupported; one of a group that is unavailable waits for it to come back.
type executors struct {
	catalog *catalog.Catalog
	// byGroup holds the Executor of each group, by key.
	byGroup map[string]worker.Executor
}

func (e executors) Route(action store.ActionIdentity) (worker.Executor, bool) {
	executor, bound := e.byGroup[action.Group]
	if !bound {
		return nil, false
	}
	switch _, _, err := e.catalog.ResolveForExecution(action.Group, action.Name); {
	case errors.Is(err, catalog.ErrUnavailable):
		return executor, false
	case err != nil:
		return nil, false
	}
	return executor, true
}

// sandboxExecutors builds the Executor of each sandbox group, and gives the group the Actions it offers: they are
// declared, not discovered, so a direct tool the roster lacks is a typo found now. Each group requests its boxes'
// WorkloadCredentials. The offered templates are read once, here, so that a missing or unsafe one stops the service
// rather than failing each create.
func sandboxExecutors(
	ctx context.Context, groups *catalog.Catalog, kube *rest.Config, patternBudget time.Duration, credentials requester.Lifecycle,
) (map[string]worker.Executor, error) {
	byGroup := map[string]worker.Executor{}
	var exec sandbox.Exec
	var kubeClient kubernetes.Interface
	for key, group := range groups.Groups() {
		binding, isSandbox := group.Executor.(catalog.PodBinding)
		if !isSandbox {
			continue
		}
		if kubeClient == nil {
			if kube == nil {
				return nil, fmt.Errorf("ActionGroup %s requires Kubernetes", key)
			}
			var err error
			if kubeClient, err = kubernetes.NewForConfig(kube); err != nil {
				return nil, err
			}
			exec = sandbox.KubernetesExec(kube, kubeClient)
		}
		inventory := sandbox.NewInventory(binding, kubeClient, exec, credentials)
		if err := inventory.CheckTemplates(ctx); err != nil {
			return nil, fmt.Errorf("ActionGroup %s: %w", key, err)
		}
		executor, err := sandbox.NewExecutor(binding, inventory, patternBudget)
		if err != nil {
			return nil, err
		}
		if err := offer(key, group, executor, executor.Actions(), groups); err != nil {
			return nil, err
		}
		byGroup[key] = executor
	}
	return byGroup, nil
}

type executionProfileSupport interface {
	SupportsExecutionProfile(action string, mode executionprofile.Mode) bool
}

// offer gives a group the Actions its executor declares, checks its profile modes, and catches a direct tool the
// roster lacks at startup.
func offer(key string, group *catalog.Group, executor worker.Executor, actions map[string]catalog.ActionDefinition, groups *catalog.Catalog) error {
	offered, err := catalog.ApplyActionProfileOverrides(group, actions)
	if err != nil {
		return fmt.Errorf("ActionGroup %s: %w", key, err)
	}
	if len(group.ActionProfileOverrides) > 0 {
		profiled, supportsProfiles := executor.(executionProfileSupport)
		if !supportsProfiles {
			return fmt.Errorf("ActionGroup %s configures execution profiles, but its executor does not support them", key)
		}
		for name, action := range offered {
			for _, id := range action.AllowedProfiles {
				profile, found := groups.Profile(id)
				if !found || !profiled.SupportsExecutionProfile(name, profile.Mode) {
					return fmt.Errorf("ActionGroup %s Action %s does not support execution profile %s", key, name, id)
				}
			}
		}
	}
	group.Actions = offered
	var unoffered []string
	for tool := range group.DirectTools {
		if _, exists := offered[tool]; !exists {
			unoffered = append(unoffered, tool)
		}
	}
	if len(unoffered) > 0 {
		slices.Sort(unoffered)
		return fmt.Errorf("ActionGroup %s direct_tools names Actions it does not offer: %q", key, unoffered)
	}
	return nil
}

// orchestrationExecutors builds the Executor of each orchestration_v1 group, and gives the group the Actions it
// offers. They reach Environments through environment, Identities through policy, and call the Session Dispatcher and
// the History Service.
func orchestrationExecutors(
	groups *catalog.Catalog, policy policypb.PolicyServiceClient,
	environment environmentpb.EnvironmentServiceClient, dispatcher dispatcherpb.SessionDispatcherClient,
	history historypb.HistoryServiceClient, directWait, patternBudget time.Duration, callerPeers ...sessiondelegation.Peers,
) (map[string]worker.Executor, error) {
	var caller sessiondelegation.Peers
	if len(callerPeers) > 0 {
		caller = callerPeers[0]
	}
	byGroup := map[string]worker.Executor{}
	for key, group := range groups.Groups() {
		binding, isOrchestration := group.Executor.(catalog.OrchestrationBinding)
		if !isOrchestration {
			continue
		}
		executor, err := orchestrationv1.NewExecutorWithProfiles(
			key, binding, policy, environment, dispatcher, history,
			caller.Environment, caller.Dispatcher, caller.History, directWait, patternBudget,
		)
		if err != nil {
			return nil, fmt.Errorf("ActionGroup %s: %w", key, err)
		}
		if err := offer(key, group, executor, executor.Actions(), groups); err != nil {
			return nil, err
		}
		byGroup[key] = executor
	}
	return byGroup, nil
}

// sessionDelegationExecutors builds the existing-environment Actions with their delegated and direct peers.
func sessionDelegationExecutors(
	groups *catalog.Catalog,
	delegated, service sessiondelegation.Peers,
	patternBudget time.Duration,
) (map[string]worker.Executor, error) {
	byGroup := map[string]worker.Executor{}
	for key, group := range groups.Groups() {
		if _, isSessionDelegation := group.Executor.(catalog.SessionDelegationBinding); !isSessionDelegation {
			continue
		}
		executor, err := sessiondelegation.NewExecutorWithProfiles(key, delegated, service, patternBudget)
		if err != nil {
			return nil, fmt.Errorf("ActionGroup %s: %w", key, err)
		}
		if err := offer(key, group, executor, executor.Actions(), groups); err != nil {
			return nil, err
		}
		byGroup[key] = executor
	}
	return byGroup, nil
}

// dial connects to p as this service's workload.
func dial(p peer) (*grpc.ClientConn, error) {
	return bearer.Dial(p.Target, p.TokenFile, time.Duration(p.RequestTimeoutSeconds*float64(time.Second)), p.TLS)
}

// mcpExecutors builds the Executor of each MCP group, which withdraws the group's Actions until its server lists them:
// a server that is down leaves its group unavailable, not the service stopped. linkages read the tokens of the
// OAuth-backed groups.
func mcpExecutors(
	groups *catalog.Catalog, linkages mcpexec.Linkages, patternBudget time.Duration,
) (map[string]*mcpexec.Executor, error) {
	byGroup := map[string]*mcpexec.Executor{}
	for key, group := range groups.Groups() {
		binding, isMCP := group.Executor.(catalog.MCPBinding)
		if !isMCP {
			continue
		}
		executor, err := mcpexec.New(groups, key, binding, linkages, mcpexec.DefaultTiming(), patternBudget)
		if err != nil {
			return nil, err
		}
		byGroup[key] = executor
	}
	return byGroup, nil
}

// webPush is the service's Web Push identity and the Notifier that delivers under it, both nil while Web Push is not
// configured.
func webPush(c config, d deps, db *sql.DB, requests *store.Store) (*push.Identity, *push.Notifier, error) {
	if !c.WebPush.Configured() {
		return nil, nil, nil
	}
	identity, err := push.NewIdentity(c.WebPush)
	if err != nil {
		return nil, nil, err
	}
	notifier, err := push.NewNotifier(db, requests, identity, c.WebPush.PublicBaseURL, d.PushTransport, push.DefaultTiming())
	return identity, notifier, err
}

// gate admits workload Identities and exact service SVIDs, with separately verified operator OIDC.
func gate(c config, d deps, callers grpcgate.Callers, policyClient policypb.PolicyServiceClient, identities auth.IdentityUIDReader) (*grpcgate.Gate, error) {
	var err error
	options := grpcgate.Options{ErrorMapper: rpc.Failure, Callers: callers, ServiceReaders: c.ServiceReaders, OperatorServices: c.OperatorServices}
	if c.ConnectionDelegationService != "" {
		options.ConnectionDelegation, err = actionConnectionDelegation(c.ConnectionDelegationService, identities)
		if err != nil {
			return nil, fmt.Errorf("configure MCP Connection delegation: %w", err)
		}
	}
	if c.SessionDelegationService != "" {
		options.SessionDelegation, err = actionSessionDelegation(identities)
		if err != nil {
			return nil, fmt.Errorf("configure Central Sampler Session delegation: %w", err)
		}
	}
	if c.RPC.HasSPIFFE() && len(c.CallerServiceAccountNamespaces) > 0 {
		options.SVID, err = policyworkload.SVIDResolver(policyClient, c.CallerServiceAccountNamespaces)
		if err != nil {
			return nil, err
		}
	}
	if c.operatorsEnabled() {
		if options.Operators, err = operator.NewVerifier(c.OperatorOIDC); err != nil {
			return nil, err
		}
	}
	return grpcgate.New(options), nil
}

// actionConnectionDelegation grants the MCP edge only the Action calls needed to serve a Connection. The actor's
// service SVID authenticates the actor independently of the effective Identity.
func actionConnectionDelegation(
	serviceActor string, identities auth.IdentityUIDReader,
) (auth.Methods, error) {
	methods := []string{
		action_servicepb.ActionService_SubmitActionRequest_FullMethodName,
		action_servicepb.ActionService_ListActionRequests_FullMethodName,
		action_servicepb.ActionService_ListActionRequestHistory_FullMethodName,
		action_servicepb.ActionService_GetActionRequest_FullMethodName,
		action_servicepb.ActionService_WatchActionRequest_FullMethodName,
		action_servicepb.ActionService_WatchActionRequests_FullMethodName,
		action_servicepb.ActionService_CancelActionRequest_FullMethodName,
		action_servicepb.ActionService_ListActionRequestEvents_FullMethodName,
		action_servicepb.ActionService_ListActionGroups_FullMethodName,
		action_servicepb.ActionService_WatchActionGroups_FullMethodName,
		action_servicepb.ActionService_WatchExecutionProfiles_FullMethodName,
		action_servicepb.ActionService_GetAction_FullMethodName,
		action_servicepb.ActionService_ListExecutionProfiles_FullMethodName,
		action_servicepb.ActionService_GetExecutionProfile_FullMethodName,
		action_servicepb.ActionService_GetActionPolicy_FullMethodName,
		action_servicepb.ActionService_WatchActionPolicy_FullMethodName,
	}
	rules := make(auth.Methods, len(methods))
	for _, method := range methods {
		rule, err := auth.Services(nil)
		if err != nil {
			return nil, err
		}
		rules[method] = rule
	}
	return rules.WithServiceDelegation(methods, []auth.ServiceDelegator{{SPIFFEID: serviceActor, ConnectionProvenance: true}}, identities)
}

// actionSessionDelegation grants the Central Sampler only the Action calls it needs to submit a
// Session-attributed request and recover its receipt. Its service certificate, not a bearer,
// authenticates the actor; the delegated Identity remains subject to the caller's PolicyBindings.
func actionSessionDelegation(identities auth.IdentityUIDReader) (auth.Methods, error) {
	methods := []string{
		action_servicepb.ActionService_ListActionGroups_FullMethodName,
		action_servicepb.ActionService_ListExecutionProfiles_FullMethodName,
		action_servicepb.ActionService_GetExecutionProfile_FullMethodName,
		action_servicepb.ActionService_SubmitActionRequest_FullMethodName,
		action_servicepb.ActionService_ListActionRequests_FullMethodName,
		action_servicepb.ActionService_GetActionRequest_FullMethodName,
		action_servicepb.ActionService_WatchActionRequest_FullMethodName,
	}
	rules := make(auth.Methods, len(methods))
	for _, method := range methods {
		rule, err := auth.Services(nil)
		if err != nil {
			return nil, err
		}
		rules[method] = rule
	}
	return rules.WithServiceDelegation(methods, []auth.ServiceDelegator{{SPIFFEID: peertls.CentralSamplerURI}}, identities)
}

// serve answers gRPC on listener, runs the dispatch worker, supervises the MCP groups' sessions, refreshes the linked
// tokens, delivers Web Push and keeps the policy index until ctx ends or the listener fails. The worker,
// the MCP groups, the refreshes and Web Push delivery drain from then on, beside the listener's shutdown, and serve
// returns once they have and the policy watches have stopped.
func serve(ctx context.Context, c config, d deps, listener net.Listener) error {
	policyClient, identities, stopIdentities, err := identitycache.Connect(ctx, c.PolicyService, identitycache.StandardGrace)
	if err != nil {
		return fmt.Errorf("connect to PolicyService: %w", err)
	}
	defer stopIdentities()
	policy := informer.NewIndex(c.argumentPatternBudget())
	admission, err := gate(c, d, policy, policyClient, identities)
	if err != nil {
		return err
	}
	db, err := openDatabase(ctx, c.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	hub, err := wakeups.Listen(
		ctx, c.DatabaseURL, store.UpdatesChannel, store.DispatchChannel, push.UpdatesChannel, linkage.UpdatesChannel,
	)
	if err != nil {
		return fmt.Errorf("Action Service PostgreSQL listener unavailable: %w", err)
	}
	defer hub.Close()

	dispatches, unsubscribe, err := hub.Subscribe(store.DispatchChannel)
	if err != nil {
		return err
	}
	defer unsubscribe()
	linkageChanges, unsubscribeLinkages, err := hub.Subscribe(linkage.UpdatesChannel)
	if err != nil {
		return err
	}
	defer unsubscribeLinkages()
	linkages, err := linkage.New(db, c.MCPServers, c.MCPClientMetadata)
	if err != nil {
		return err
	}
	if err := linkages.RemoveUnconfigured(ctx); err != nil {
		return fmt.Errorf("removing the linkages of unconfigured MCP servers: %w", err)
	}
	registrations, err := requester.NewPolicyService(policyClient)
	if err != nil {
		return err
	}
	byGroup, err := sandboxExecutors(ctx, c.ActionGroups, d.Kube, c.argumentPatternBudget(), registrations)
	if err != nil {
		return err
	}
	var orchestrationEnvironment environmentpb.EnvironmentServiceClient
	var orchestrationDispatcher dispatcherpb.SessionDispatcherClient
	var orchestrationHistory historypb.HistoryServiceClient
	// Both are set exactly when an orchestration_v1 group is configured.
	if c.SessionDispatcher != nil {
		dispatcher, err := dial(*c.SessionDispatcher)
		if err != nil {
			return err
		}
		defer dispatcher.Close()
		history, err := dial(*c.HistoryService)
		if err != nil {
			return err
		}
		defer history.Close()
		environmentConnection := dispatcher
		if c.EnvironmentService != nil {
			environmentConnection, err = dial(*c.EnvironmentService)
			if err != nil {
				return fmt.Errorf("dial Environment Service: %w", err)
			}
			defer environmentConnection.Close()
		}
		orchestrationEnvironment = environmentpb.NewEnvironmentServiceClient(environmentConnection)
		orchestrationDispatcher = dispatcherpb.NewSessionDispatcherClient(dispatcher)
		orchestrationHistory = historypb.NewHistoryServiceClient(history)
	}
	profilePeers := sessiondelegation.Peers{Identities: policyClient}
	if c.serviceProfileRequirements().Environment {
		conn, err := dial(*c.EnvironmentService)
		if err != nil {
			return fmt.Errorf("dial service-principal Environment Service: %w", err)
		}
		defer conn.Close()
		profilePeers.Environment = environmentpb.NewEnvironmentServiceClient(conn)
	}
	if c.SessionServiceDispatcher != nil {
		conn, err := dial(*c.SessionServiceDispatcher)
		if err != nil {
			return fmt.Errorf("dial service-principal Session Dispatcher: %w", err)
		}
		defer conn.Close()
		profilePeers.Dispatcher = dispatcherpb.NewSessionDispatcherClient(conn)
	}
	if c.SessionServiceHistory != nil {
		conn, err := dial(*c.SessionServiceHistory)
		if err != nil {
			return fmt.Errorf("dial service-principal History Service: %w", err)
		}
		defer conn.Close()
		profilePeers.History = historypb.NewHistoryServiceClient(conn)
	}
	var callerPeers sessiondelegation.Peers
	// The delegated Dispatcher peer also serves EnvironmentService unless its dedicated SVID peer is configured.
	// Delegation remains attached to each EnvironmentService call, and dispatcher methods keep this connection.
	if c.SessionDelegationDispatcher != nil {
		dispatcherConn, err := workloadgrpc.DialDelegated(
			c.SessionDelegationDispatcher.Target, c.SessionDelegationDispatcher.TokenFile,
			time.Duration(c.SessionDelegationDispatcher.RequestTimeoutSeconds*float64(time.Second)),
			c.SessionDelegationDispatcher.TLS,
			workloadgrpc.ClientInterceptors{},
		)
		if err != nil {
			return fmt.Errorf("dial delegated Environment Service and Session Dispatcher: %w", err)
		}
		defer dispatcherConn.Close()
		environmentConn := dispatcherConn
		if c.EnvironmentService != nil {
			environmentConn, err = workloadgrpc.DialDelegated(
				c.EnvironmentService.Target, c.EnvironmentService.TokenFile,
				time.Duration(c.EnvironmentService.RequestTimeoutSeconds*float64(time.Second)),
				c.EnvironmentService.TLS,
				workloadgrpc.ClientInterceptors{},
			)
			if err != nil {
				return fmt.Errorf("dial delegated Environment Service: %w", err)
			}
			defer environmentConn.Close()
		}
		historyConn, err := workloadgrpc.DialDelegated(
			c.SessionDelegationHistory.Target, c.SessionDelegationHistory.TokenFile,
			time.Duration(c.SessionDelegationHistory.RequestTimeoutSeconds*float64(time.Second)),
			c.SessionDelegationHistory.TLS,
			workloadgrpc.ClientInterceptors{},
		)
		if err != nil {
			return fmt.Errorf("dial delegated History Service: %w", err)
		}
		defer historyConn.Close()
		callerPeers = sessiondelegation.Peers{
			Environment: environmentpb.NewEnvironmentServiceClient(environmentConn),
			Dispatcher:  dispatcherpb.NewSessionDispatcherClient(dispatcherConn),
			History:     historypb.NewHistoryServiceClient(historyConn),
		}
		delegated, err := sessionDelegationExecutors(c.ActionGroups, callerPeers, profilePeers, c.argumentPatternBudget())
		if err != nil {
			return err
		}
		maps.Copy(byGroup, delegated)
	}
	if c.SessionDispatcher != nil {
		orchestrators, err := orchestrationExecutors(c.ActionGroups, policyClient,
			orchestrationEnvironment, orchestrationDispatcher, orchestrationHistory,
			time.Duration(c.DirectWaitSeconds*float64(time.Second)), c.argumentPatternBudget(), callerPeers)
		if err != nil {
			return err
		}
		maps.Copy(byGroup, orchestrators)
	}
	requests := store.New(db)
	supervisors, err := mcpExecutors(c.ActionGroups, linkages, c.argumentPatternBudget())
	if err != nil {
		return err
	}
	for key, executor := range supervisors {
		byGroup[key] = executor
	}
	pushIdentity, notifier, err := webPush(c, d, db, requests)
	if err != nil {
		return err
	}
	// pushChanges wakes the notifier on each commit to a request.
	var pushChanges <-chan struct{}
	if notifier != nil {
		var unsubscribe func()
		if pushChanges, unsubscribe, err = hub.Subscribe(store.UpdatesChannel); err != nil {
			return err
		}
		defer unsubscribe()
	}
	actions := executors{catalog: c.ActionGroups, byGroup: byGroup}
	dispatcher, err := worker.New(requests, actions, worker.DefaultTiming())
	if err != nil {
		return err
	}
	visibility, err := policies.NewVisibility(policies.GitHubAPIBaseURL, policies.VisibilityTTL)
	if err != nil {
		return err
	}

	policyInformer, err := informer.New(policyClient, policy, c.PolicyNamespace, identities)
	if err != nil {
		return err
	}
	// Until the watches have listed, the replica is not ready and the index admits no caller and resolves no binding.
	watchContext, stopWatching := context.WithCancel(ctx)
	watching := make(chan struct{})
	go func() {
		defer close(watching)
		policyInformer.Run(watchContext)
	}()
	defer func() {
		stopWatching()
		<-watching
	}()

	// A replica whose watches are failing would auto-decide from a copy it cannot vouch for, so it leaves
	// the Service instead.
	health := probes.New(db, hub, probes.Dependency{
		Name:  "policy index",
		Ready: policy.Health.Available,
		Facts: func() []any {
			facts := policy.Health.Status()
			return []any{"synced", facts.Synced, "draining", facts.Draining, "failing", facts.Failing}
		},
	})
	grpcOptions := []grpc.ServerOption{
		observability.GRPCServerOption(),
		grpc.ChainUnaryInterceptor(admission.UnaryInterceptor), grpc.ChainStreamInterceptor(admission.StreamInterceptor),
	}
	transport, err := c.RPC.ServerCredentialsWithServices(peertls.ActionsURI)
	if err != nil {
		return fmt.Errorf("Action Service RPC TLS: %w", err)
	}
	if transport != nil {
		grpcOptions = append(grpcOptions, grpc.Creds(transport))
	}
	grpcServer := grpc.NewServer(grpcOptions...)
	healthpb.RegisterHealthServer(grpcServer, health)
	actionAPI := rpc.NewService(requests, hub, c.ActionGroups, admission, policy, rpc.Submissions{
		Executors: actions, Provider: policies.NewProvider(visibility),
	})
	action_servicepb.RegisterActionServiceServer(grpcServer, actionAPI)
	previews := rpc.IntegrationPreviews{
		GitHub: make(map[string]rpc.GitHubPreviewProvider), Tana: make(map[string]rpc.TanaPreviewProvider),
		GoogleCalendar: make(map[string]rpc.CalendarPreviewProvider),
		Gmail:          make(map[string]rpc.GmailPreviewProvider), Grocy: make(map[string]rpc.GrocyPreviewProvider),
	}
	for key, group := range c.ActionGroups.Groups() {
		if binding, ok := group.Executor.(catalog.MCPBinding); ok && binding.PresentationBindingID != "" {
			previews.GitHub[binding.PresentationBindingID] = supervisors[key]
			previews.Tana[binding.PresentationBindingID] = supervisors[key]
			previews.GoogleCalendar[binding.PresentationBindingID] = supervisors[key]
			previews.Gmail[binding.PresentationBindingID] = supervisors[key]
			previews.Grocy[binding.PresentationBindingID] = supervisors[key]
		}
	}
	operator_action_servicepb.RegisterOperatorActionServiceServer(grpcServer, rpc.NewOperatorService(requests, hub, admission, linkages, previews))
	// The callback is public: its single-use state, not a bearer, authorizes completion.
	linkage_servicepb.RegisterLinkageServiceServer(grpcServer, linkage.NewService(linkages))
	web_push_servicepb.RegisterWebPushServiceServer(grpcServer, rpc.NewPushService(push.NewSubscriptions(db), pushIdentity, hub, admission))
	working, drain := context.WithCancel(ctx)
	var supervising sync.WaitGroup
	for _, executor := range supervisors {
		supervising.Go(func() { executor.Run(working) })
	}
	supervising.Go(func() { linkages.Run(working) })
	// A commit to a linkage, on any replica, may make an OAuth-backed group usable or unusable.
	supervising.Go(func() {
		for {
			select {
			case <-working.Done():
				return
			case <-linkageChanges:
				for _, executor := range supervisors {
					executor.LinkageChanged()
				}
			}
		}
	})
	if notifier != nil {
		supervising.Go(func() { notifier.Run(working, pushChanges) })
	}
	// The worker reads the pending dispatches again on a dispatch and whenever a group changes, which can make its
	// Executor ready.
	wakeups := make(chan struct{}, 1)
	go func() {
		changed := c.ActionGroups.Changed()
		for {
			select {
			case <-working.Done():
				return
			case <-dispatches:
			case <-changed:
				changed = c.ActionGroups.Changed()
			}
			select {
			case wakeups <- struct{}{}:
			default:
			}
		}
	}()
	worked := make(chan struct{})
	go func() {
		defer close(worked)
		dispatcher.Run(working, wakeups)
	}()
	failed := make(chan error, 1)
	go func() { failed <- fmt.Errorf("gRPC listener: %w", grpcServer.Serve(listener)) }()
	var result error
	select {
	case result = <-failed:
	case <-ctx.Done():
		result = ctx.Err()
	}
	health.Drain()
	admission.Drain()
	drain()
	stopped, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer cancel()
	graceful.Stop(stopped, grpcServer)
	<-worked
	supervising.Wait()
	return result
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	handled, err := migrate.RunOnly(ctx, os.Args[1:], databaseURLSecretEnv, migrations.Up)
	if err != nil {
		slog.Error("Action Service migration failed", "error", err)
		os.Exit(1)
	}
	if handled {
		return
	}
	c, err := loadConfig()
	if err != nil {
		slog.Error("invalid Action Service configuration", "error", err)
		os.Exit(2)
	}
	shutdownTracing, err := observability.Init(ctx, "action-service")
	if err != nil {
		slog.Error("Action Service tracing setup failed", "error", err)
		os.Exit(1)
	}
	err = run(ctx, c)
	shutdownTracing()
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("Action Service stopped", "error", err)
		os.Exit(1)
	}
}
