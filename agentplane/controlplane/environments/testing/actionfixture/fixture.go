// Package actionfixture serves the Environments Action methods with PostgreSQL and a real policy feed.
package actionfixture

import (
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/service"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"google.golang.org/grpc"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// RunTests migrates the shared Environments test database.
func RunTests(run func() int) int { return recordstoretesting.RunTests(run) }

type Fixture struct {
	Actions *grpc.ClientConn
	UID     string
	Running func() bool
}

// New records an Environment owned by other and waits for the operator's grant to reach the receiver.
func New(t *testing.T, policy *policyservice.Fixture, operator auth.Identity, ownerUID string) Fixture {
	t.Helper()
	identities := policy.View()
	rules := access.NewIndex()
	health := watchhealth.New()
	watches := reader.NewWatches(health)
	feed, err := reader.WatchPolicy(watches, policy.Policy(), policy.Namespace(), identities)
	if err != nil {
		t.Fatal(err)
	}
	reader.WatchRules(feed, rules)
	done := make(chan struct{})
	go func() { defer close(done); watches.Run(t.Context()) }()
	t.Cleanup(func() { <-done })
	eventually.Eventually(t, "the Environment receiver's operator admin grant", func() bool {
		return health.Available() && access.IsAdmin(rules, reader.Identity{UID: operator.UID})
	})

	env := &environmentapi.Environment{
		Namespace: policy.Namespace(), Name: "test-foreign-environment",
		Spec: environmentapi.EnvironmentSpec{Running: true, Identity: &environmentapi.IdentityRef{UID: ownerUID}},
	}
	records, db := recordstoretesting.Listening(t)
	recordstoretesting.Record(t, db, env)
	objects := fake.NewClientBuilder().WithScheme(testscheme.New(t)).Build()
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: policy.Namespace(), Objects: objects, Records: recordstore.Records{Store: records}, Identities: identities, EnvironmentRules: rules,
		PolicyReady: func() error {
			if !health.Available() {
				return errors.New("Environment policy feed unavailable")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	server, err := service.New(policy.Namespace(), objects, identities, runtimeconfig.Catalog{}, manager, service.Options{
		Claims: environmentclaims.Disabled(), Records: records, MinimumIdleSuspendAfter: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	rule, err := auth.Services(nil)
	if err != nil {
		t.Fatal(err)
	}
	action := environmentpb.EnvironmentService_SuspendEnvironment_FullMethodName
	methods := auth.Methods{action: rule}
	methods, err = methods.WithServiceDelegation([]string{action},
		[]auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, identities)
	if err != nil {
		t.Fatal(err)
	}
	tls := grpcmethods.ServeTLS(t, peertls.EnvironmentControllerURI, methods, func(rpc *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(rpc, server)
	})
	credentials := tls.CA.IssueClientTLS(t, peertls.ActionsURI, peertls.EnvironmentControllerURI)
	conn, err := workloadgrpc.DialDelegated(tls.Address, 10*time.Second, credentials, workloadgrpc.ClientInterceptors{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return Fixture{
		Actions: conn, UID: string(env.UID),
		Running: func() bool {
			t.Helper()
			current, err := records.Get(t.Context(), types.NamespacedName{Namespace: env.Namespace, Name: env.Name})
			if err != nil {
				t.Fatal(err)
			}
			return current.Spec.Running
		},
	}
}
