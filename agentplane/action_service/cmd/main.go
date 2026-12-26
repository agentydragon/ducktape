// Command actions is the Go Action Service, over the Action Service's PostgreSQL database. It serves Action,
// operator, linkage, Web Push and health APIs over gRPC. It runs the dispatch worker, which
// runs the Actions of the sandbox, orchestration_v1, native service and MCP groups, refreshes linked OAuth tokens,
// pushes requests awaiting a Decision to operators' browsers when Web Push is configured, and keeps its policy index
// equal to the API server's.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/linkage_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/web_push/web_push_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/environments"
	"github.com/agentydragon/ducktape/agentplane/action_service/executionprofile"
	historyactions "github.com/agentydragon/ducktape/agentplane/action_service/history"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/grpcgate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/informer"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/policies"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/linkage"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/mcpexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/push"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/subscriptions"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/migrations"
	orchestrationv1 "github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1"
	"github.com/agentydragon/ducktape/agentplane/action_service/sandbox"
	sessiondispatcher "github.com/agentydragon/ducktape/agentplane/action_service/session_dispatcher"
	threadactions "github.com/agentydragon/ducktape/agentplane/action_service/threads"
	environmentpb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/grpc/svidclient"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	threadspb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threads/threadspb"
	// Aliased: agentplane/net/listener is also `listener`.
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	authlistener "github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/identity/operator"
	"github.com/agentydragon/ducktape/agentplane/kubeclient"
	"github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	policyworkload "github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/postgres/probes"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/servicecmd"
	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

const (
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
	if c.actionGroups == nil {
		return false
	}
	for _, group := range c.actionGroups.Groups() {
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
	if err := migrate.Run(ctx, c.databaseURL, migrations.Up); err != nil {
		return fmt.Errorf("migrate Action Service database: %w", err)
	}
	cluster, err := inClusterDeps(c)
	if err != nil {
		return err
	}
	ln, err := listener.Open(c.settings.GetRpc().GetListenAddress())
	if err != nil {
		return err
	}
	defer ln.Close()
	return serve(ctx, c, cluster, ln)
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

type declaredExecutor interface {
	worker.Executor
	Actions() map[string]catalog.ActionDefinition
}

// declaredExecutors checks each group's declared Actions before registering its executor.
// MCP groups discover their Actions asynchronously.
func declaredExecutors[B catalog.Binding](groups *catalog.Catalog, build func(string, B) (declaredExecutor, error)) (map[string]worker.Executor, error) {
	byGroup := map[string]worker.Executor{}
	for key, group := range groups.Groups() {
		binding, ok := group.Executor.(B)
		if !ok {
			continue
		}
		executor, err := build(key, binding)
		if err != nil {
			return nil, fmt.Errorf("ActionGroup %s: %w", key, err)
		}
		if err := offer(key, group, executor, groups); err != nil {
			return nil, err
		}
		byGroup[key] = executor
	}
	return byGroup, nil
}

// Check the offered templates once at startup so a missing or unsafe template stops the service. Each group's
// inventory is also the operator's.
func sandboxExecutors(
	ctx context.Context, groups *catalog.Catalog, kube *rest.Config, patternBudget time.Duration, credentials requester.Lifecycle,
) (map[string]worker.Executor, rpc.ActionBoxes, error) {
	var exec sandbox.Exec
	var kubeClient kubernetes.Interface
	boxes := rpc.ActionBoxes{}
	executors, err := declaredExecutors(groups, func(key string, binding catalog.PodBinding) (declaredExecutor, error) {
		if kubeClient == nil {
			if kube == nil {
				return nil, errors.New("sandbox executor requires Kubernetes")
			}
			var err error
			if kubeClient, err = kubernetes.NewForConfig(kube); err != nil {
				return nil, err
			}
			exec = sandbox.KubernetesExec(kube, kubeClient)
		}
		inventory := sandbox.NewInventory(binding, kubeClient, exec, credentials)
		if err := inventory.CheckTemplates(ctx); err != nil {
			return nil, err
		}
		boxes[key] = inventory
		return sandbox.NewExecutor(binding, inventory, patternBudget)
	})
	return executors, boxes, err
}

type executionProfileSupport interface {
	SupportsExecutionProfile(action string, mode executionprofile.Mode) bool
}

// offer gives a group the Actions its executor declares, checks its profile modes, and catches a direct tool the
// roster lacks at startup.
func offer(key string, group *catalog.Group, executor declaredExecutor, groups *catalog.Catalog) error {
	offered, err := catalog.ApplyActionProfileOverrides(group, executor.Actions())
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

func orchestrationExecutors(
	groups *catalog.Catalog, policy policypb.PolicyServiceClient,
	environment environmentpb.EnvironmentServiceClient, directWait, patternBudget time.Duration,
) (map[string]worker.Executor, error) {
	return declaredExecutors(groups, func(key string, binding catalog.OrchestrationBinding) (declaredExecutor, error) {
		return orchestrationv1.NewExecutor(key, binding, policy, environment, directWait, patternBudget)
	})
}

// Each service owns both its operations and the direct clients they require.
var serviceFactories = map[string]struct {
	newExecutor  func(serviceexec.Peers, serviceexec.Peers, time.Duration) (*serviceexec.Executor, error)
	requirements func(string) serviceexec.ServicePeerRequirements
}{
	catalog.Environments:      {environments.NewExecutor, environments.RequiredServicePeers},
	catalog.SessionDispatcher: {sessiondispatcher.NewExecutor, sessiondispatcher.RequiredServicePeers},
	catalog.Threads:           {threadactions.NewExecutor, threadactions.RequiredServicePeers},
	catalog.History:           {historyactions.NewExecutor, historyactions.RequiredServicePeers},
}

func serviceExecutors(
	groups *catalog.Catalog,
	delegated, service serviceexec.Peers,
	patternBudget time.Duration,
) (map[string]worker.Executor, error) {
	return declaredExecutors(groups, func(_ string, binding catalog.ServiceBinding) (declaredExecutor, error) {
		return serviceFactories[binding.Kind].newExecutor(delegated, service, patternBudget)
	})
}

func dialDelegated(p *actionconfig.ServicePeer) (*grpc.ClientConn, error) {
	return workloadgrpc.DialDelegated(p.GetTarget(), requestTimeout(p), peertls.ClientTLSFromConfig(p.GetTls()), workloadgrpc.ClientInterceptors{})
}

// dial connects to p as this service's workload.
func dial(p *actionconfig.ServicePeer) (*grpc.ClientConn, error) {
	return svidclient.Dial(p.GetTarget(), requestTimeout(p), peertls.ClientTLSFromConfig(p.GetTls()))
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
	settings := c.settings.GetWebPush()
	if settings == nil {
		return nil, nil, nil
	}
	identity, err := push.NewIdentity(settings, c.webPushPrivateKey)
	if err != nil {
		return nil, nil, err
	}
	notifier, err := push.NewNotifier(db, requests, identity, settings.GetPublicBaseUrl(), d.PushTransport, push.DefaultTiming())
	return identity, notifier, err
}

// gate admits workload Identities and exact service SVIDs, with separately verified operator OIDC.
func gate(c config, d deps, callers grpcgate.Callers, policyClient policypb.PolicyServiceClient, identities auth.IdentityUIDReader) (*grpcgate.Gate, error) {
	var err error
	options := grpcgate.Options{ErrorMapper: rpc.Failure, Callers: callers, ServiceReaders: c.settings.GetServiceReaders(), OperatorServices: c.settings.GetOperatorServices()}
	if service := c.settings.GetConnectionDelegationService(); service != "" {
		options.ConnectionDelegation, err = actionConnectionDelegation(service, identities)
		if err != nil {
			return nil, fmt.Errorf("configure MCP Connection delegation: %w", err)
		}
	}
	if c.settings.GetSessionDelegationService() != "" {
		options.SessionDelegation, err = actionSessionDelegation(identities)
		if err != nil {
			return nil, fmt.Errorf("configure Central Sampler Session delegation: %w", err)
		}
	}
	if namespaces := c.settings.GetCallerServiceAccountNamespaces(); len(namespaces) > 0 {
		options.SVID, err = policyworkload.SVIDResolver(policyClient, namespaces)
		if err != nil {
			return nil, err
		}
	}
	if oidc := c.settings.GetOperatorOidc(); oidc != nil {
		if options.Operators, err = operator.NewVerifier(operator.SettingsFromConfig(oidc)); err != nil {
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
	policyClient, identities, stopIdentities, err := identitycache.Connect(ctx, c.policyService(), identitycache.StandardGrace)
	if err != nil {
		return fmt.Errorf("connect to PolicyService: %w", err)
	}
	defer stopIdentities()
	policy := informer.NewIndex(c.argumentPatternBudget())
	admission, err := gate(c, d, policy, policyClient, identities)
	if err != nil {
		return err
	}
	db, err := openDatabase(ctx, c.databaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	migrationDB, err := postgres.Open(ctx, c.databaseURL, 1, 1)
	if err != nil {
		return fmt.Errorf("open background migration pool: %w", err)
	}
	defer migrationDB.Close()
	migrationRunner, err := migrations.Background.Runner(migrationDB, background.OptionsFromConfig(c.settings.GetBackgroundMigrations()))
	if err != nil {
		return fmt.Errorf("configure background migrations: %w", err)
	}
	hub, err := wakeups.Listen(
		ctx, c.databaseURL, store.UpdatesChannel, store.DispatchChannel, push.UpdatesChannel, linkage.UpdatesChannel,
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
	linkages, err := linkage.New(db, c.settings.GetMcpServers(), c.settings.GetMcpClientMetadata())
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
	byGroup, boxes, err := sandboxExecutors(ctx, c.actionGroups, d.Kube, c.argumentPatternBudget(), registrations)
	if err != nil {
		return err
	}
	var orchestrationEnvironment environmentpb.EnvironmentServiceClient
	var orchestrationDispatcher dispatcherpb.SessionDispatcherClient
	if c.settings.GetSessionDispatcher() != nil {
		dispatcher, err := dial(c.settings.GetSessionDispatcher())
		if err != nil {
			return err
		}
		defer dispatcher.Close()
		environmentConnection := dispatcher
		if c.settings.GetEnvironmentService() != nil {
			environmentConnection, err = dial(c.settings.GetEnvironmentService())
			if err != nil {
				return fmt.Errorf("dial Environment Service: %w", err)
			}
			defer environmentConnection.Close()
		}
		orchestrationEnvironment = environmentpb.NewEnvironmentServiceClient(environmentConnection)
		orchestrationDispatcher = dispatcherpb.NewSessionDispatcherClient(dispatcher)
	}
	profilePeers := serviceexec.Peers{Identities: policyClient}
	if c.serviceProfileRequirements().Environment {
		conn, err := dial(c.settings.GetEnvironmentService())
		if err != nil {
			return fmt.Errorf("dial service-principal Environment Service: %w", err)
		}
		defer conn.Close()
		profilePeers.Environment = environmentpb.NewEnvironmentServiceClient(conn)
	}
	if c.settings.GetSessionServiceDispatcher() != nil {
		conn, err := dial(c.settings.GetSessionServiceDispatcher())
		if err != nil {
			return fmt.Errorf("dial service-principal Session Dispatcher: %w", err)
		}
		defer conn.Close()
		profilePeers.Dispatcher = dispatcherpb.NewSessionDispatcherClient(conn)
	}
	if c.settings.GetSessionServiceHistory() != nil {
		conn, err := dial(c.settings.GetSessionServiceHistory())
		if err != nil {
			return fmt.Errorf("dial service-principal History Service: %w", err)
		}
		defer conn.Close()
		profilePeers.History = historypb.NewHistoryServiceClient(conn)
	}
	var callerPeers serviceexec.Peers
	if c.settings.GetSessionDelegationDispatcher() != nil {
		conn, err := dialDelegated(c.settings.GetSessionDelegationDispatcher())
		if err != nil {
			return fmt.Errorf("dial delegated Session Dispatcher: %w", err)
		}
		defer conn.Close()
		callerPeers.Dispatcher = dispatcherpb.NewSessionDispatcherClient(conn)
		if c.settings.GetEnvironmentService() == nil {
			callerPeers.Environment = environmentpb.NewEnvironmentServiceClient(conn)
		}
	}
	if c.settings.GetEnvironmentService() != nil && c.delegatedPeerRequirements().Environment {
		conn, err := dialDelegated(c.settings.GetEnvironmentService())
		if err != nil {
			return fmt.Errorf("dial delegated Environment Service: %w", err)
		}
		defer conn.Close()
		callerPeers.Environment = environmentpb.NewEnvironmentServiceClient(conn)
	}
	if c.settings.GetSessionDelegationHistory() != nil {
		conn, err := dialDelegated(c.settings.GetSessionDelegationHistory())
		if err != nil {
			return fmt.Errorf("dial delegated History Service: %w", err)
		}
		defer conn.Close()
		callerPeers.History = historypb.NewHistoryServiceClient(conn)
	}
	if peer := c.settings.GetThreadService(); peer != nil {
		conn, err := dialDelegated(peer)
		if err != nil {
			return fmt.Errorf("dial delegated Thread Service: %w", err)
		}
		defer conn.Close()
		callerPeers.Threads = threadspb.NewThreadServiceClient(conn)
	}
	var visibility policies.ObserverVisibility
	var hintClient readspb.GitHubHintsClient
	var hints githubHints
	if peer := c.settings.GetGithubObserver(); peer != nil {
		conn, err := dial(peer)
		if err != nil {
			return fmt.Errorf("GitHub Observer: %w", err)
		}
		defer conn.Close()
		visibility.Client = readspb.NewGitHubReadsClient(conn)
		hintClient = readspb.NewGitHubHintsClient(conn)
		hints = make(githubHints, 1)
		callerPeers.Observations = readspb.NewGitHubObservationsClient(conn)
	}
	native, err := serviceExecutors(c.actionGroups, callerPeers, profilePeers, c.argumentPatternBudget())
	if err != nil {
		return err
	}
	maps.Copy(byGroup, native)
	if c.settings.GetSessionDispatcher() != nil {
		orchestrators, err := orchestrationExecutors(c.actionGroups, policyClient,
			orchestrationEnvironment, c.directWait(), c.argumentPatternBudget())
		if err != nil {
			return err
		}
		maps.Copy(byGroup, orchestrators)
	}
	requests := store.New(db)
	supervisors, err := mcpExecutors(c.actionGroups, linkages, c.argumentPatternBudget())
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
	if hints != nil {
		for key, group := range c.actionGroups.Groups() {
			if binding, ok := group.Executor.(catalog.MCPBinding); ok && binding.PresentationBindingID != "" {
				byGroup[key] = hintingExecutor{Executor: supervisors[key], contracts: binding.PresentationContracts, hints: hints}
			}
		}
	}

	actions := executors{catalog: c.actionGroups, byGroup: byGroup}
	dispatcher, err := worker.New(requests, actions, worker.DefaultTiming())
	if err != nil {
		return err
	}
	policyInformer, err := informer.New(policyClient, policy, c.settings.GetPolicyNamespace(), identities)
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
	transport, err := authlistener.ServerCredentialsWithServices(c.settings.GetRpc(), peertls.ActionsURI)
	if err != nil {
		return fmt.Errorf("Action Service RPC TLS: %w", err)
	}
	if transport != nil {
		grpcOptions = append(grpcOptions, grpc.Creds(transport))
	}
	grpcServer := grpc.NewServer(grpcOptions...)
	healthpb.RegisterHealthServer(grpcServer, health)
	actionAPI := rpc.NewService(requests, hub, c.actionGroups, admission, policy, rpc.Submissions{
		Executors: actions, Provider: policies.NewProvider(visibility),
	})
	action_servicepb.RegisterActionServiceServer(grpcServer, actionAPI)
	previews := rpc.IntegrationPreviews{
		GitHub: make(map[string]rpc.GitHubPreviewProvider), Tana: make(map[string]rpc.TanaPreviewProvider),
		GoogleCalendar: make(map[string]rpc.CalendarPreviewProvider),
		Gmail:          make(map[string]rpc.GmailPreviewProvider), Grocy: make(map[string]rpc.GrocyPreviewProvider),
	}
	for key, group := range c.actionGroups.Groups() {
		if binding, ok := group.Executor.(catalog.MCPBinding); ok && binding.PresentationBindingID != "" {
			previews.GitHub[binding.PresentationBindingID] = supervisors[key]
			previews.Tana[binding.PresentationBindingID] = supervisors[key]
			previews.GoogleCalendar[binding.PresentationBindingID] = supervisors[key]
			previews.Gmail[binding.PresentationBindingID] = supervisors[key]
			previews.Grocy[binding.PresentationBindingID] = supervisors[key]
		}
	}
	operator_action_servicepb.RegisterOperatorActionServiceServer(grpcServer, rpc.NewOperatorService(requests, hub, admission, linkages, previews, boxes))
	// The callback is public: its single-use state, not a bearer, authorizes completion.
	linkage_servicepb.RegisterLinkageServiceServer(grpcServer, linkage.NewService(linkages))
	web_push_servicepb.RegisterWebPushServiceServer(grpcServer, rpc.NewPushService(push.NewSubscriptions(db), pushIdentity, hub, admission))
	working, drain := context.WithCancel(ctx)
	var supervising sync.WaitGroup
	if hintClient != nil {
		supervising.Go(func() { hints.run(working, hintClient) })
	}
	if orchestrationDispatcher != nil {
		supervising.Go(func() {
			subscriptions.Run(working, db, orchestrationDispatcher, requestTimeout(c.settings.GetSessionDispatcher()))
		})
	}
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
		changed := c.actionGroups.Changed()
		for {
			select {
			case <-working.Done():
				return
			case <-dispatches:
			case <-changed:
				changed = c.actionGroups.Changed()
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
	supervising.Go(func() { migrationRunner.Run(working) })
	result := graceful.Wait(ctx, failed)
	health.Drain()
	admission.Drain()
	drain()
	stopped, cancel := graceful.DrainContext(ctx)
	defer cancel()
	graceful.Stop(stopped, grpcServer)
	<-worked
	supervising.Wait()
	return result
}

func auditThreadResults() error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	url := os.Getenv(databaseURLSecretEnv)
	if url == "" {
		return fmt.Errorf("%s is required", databaseURLSecretEnv)
	}
	db, err := openDatabase(ctx, url)
	if err != nil {
		return errors.New("cannot open Actions database")
	}
	defer db.Close()
	counts, err := migrations.AuditThreadResults(ctx, db)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(os.Stdout).Encode(counts); err != nil {
		return err
	}
	for _, count := range counts {
		if count.Unverified != 0 {
			return errors.New("some Thread results did not round-trip")
		}
	}
	return nil
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "audit-thread-results" {
		if len(os.Args) != 2 {
			fmt.Fprintln(os.Stderr, "usage: actions audit-thread-results")
			os.Exit(2)
		}
		if err := auditThreadResults(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	servicecmd.Command[config]{
		Name: "Action Service", TelemetryName: "action-service",
		DatabaseURLEnv: databaseURLSecretEnv, Up: migrations.Up,
		Load: loadConfig, Run: run,
	}.Main()
}
