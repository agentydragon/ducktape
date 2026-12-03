package main

import (
	"context"
	"crypto/x509"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestSVIDListenerPinsIdentitySubscriptionsAndRejectsDeletedSandbox(t *testing.T) {
	policy, _ := workloadauthtesting.PolicyWithWorkloadReader(t, kube, testNamespace, peertls.NotificationsURI, peertls.NotificationsURI, []string{testNamespace})
	workload := workloadauthtesting.NewIdentityWorkload(t, kube, policy, testNamespace, "svid-"+uuid.NewString())
	other := workloadauthtesting.NewIdentityWorkload(t, kube, policy, testNamespace, "svid-"+uuid.NewString())
	setSandboxIdentity(t, &workload)
	setSandboxIdentity(t, &other)
	ca := peertlstesting.NewCA(t)
	serving := ca.IssueWithUsage(t, peertls.NotificationsURI, x509.ExtKeyUsageServerAuth)
	service := start(t, func(c *config) {
		c.PolicyService = policy.Peer()
		c.ResolveWorkloadsViaPolicyService = true
		c.RPC.TLS = &listener.TLS{CertFile: serving.CertFile, KeyFile: serving.KeyFile}
		c.RPC.Auth = append(c.RPC.Auth, &listener.SPIFFEAuth{CAFile: serving.CAFile})
	})
	subscriptions := subscriptionstore.New(service.db, transaction.New(service.db), defaultConfig().Quotas)
	owner := subscriptionstore.Owner{Identity: model.Identity{Name: workload.Identity.Name, UID: string(workload.Identity.UID)}}
	if _, err := subscriptions.Subscribe(t.Context(), owner, sourceadapter.Subscribe{
		SessionID: "svid-session", IdempotencyKey: "svid", LifetimeDays: 7,
		Source: sourceadapter.WrapActionsSource(model.ActionsSource{RequestID: uuid.New()}),
	}, sourceadapter.ActionsAuthorization{}); err != nil {
		t.Fatal(err)
	}

	for i, caller := range []workloadauthtesting.IdentityWorkload{workload, other} {
		config := ca.Issue(t, caller.URI)
		credentials, err := config.ClientCredentials(peertls.NotificationsURI)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := grpc.NewClient(service.rpcAddress, grpc.WithTransportCredentials(credentials))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
		defer cancel()
		response, err := notificationspb.NewNotificationsClient(conn).ListSubscriptions(ctx, &notificationspb.ListSubscriptionsRequest{})
		if err != nil {
			t.Fatal(err)
		}
		_, mixedErr := notificationspb.NewNotificationsClient(conn).ListSubscriptions(
			metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+sandboxToken), &notificationspb.ListSubscriptionsRequest{},
		)
		if status.Code(mixedErr) != codes.Unauthenticated {
			t.Fatalf("SVID plus bearer authenticated: %v", mixedErr)
		}
		want := 0
		if i == 0 {
			want = 1
		}
		if len(response.GetSubscriptions()) != want {
			t.Fatalf("caller %s sees %d subscriptions, want %d", caller.Sandbox.Name, len(response.GetSubscriptions()), want)
		}
		if i == 0 {
			caller.Workload.Delete(t)
			denied, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			_, err = notificationspb.NewNotificationsClient(conn).ListSubscriptions(denied, &notificationspb.ListSubscriptionsRequest{})
			cancel()
			if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("deleted Sandbox authenticated on existing TLS connection: %v", err)
			}
		}
	}
}

func setSandboxIdentity(t *testing.T, workload *workloadauthtesting.IdentityWorkload) {
	t.Helper()
	current := workload.Sandbox.DeepCopy()
	current.Spec.Identity = &sandboxapi.IdentityRef{Name: workload.Identity.Name}
	if err := workload.Objects.Update(t.Context(), current); err != nil {
		t.Fatal(err)
	}
	workload.Sandbox = current
}

// Start the production listener so component allowlists cannot mask a TLS admission mismatch.
func TestProductionListenerAdmitsOnlyGrantedServiceDiagnostics(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	serving := ca.IssueWithUsage(t, peertls.NotificationsURI, x509.ExtKeyUsageServerAuth)
	service := start(t, func(c *config) {
		c.RPC.TLS = &listener.TLS{CertFile: serving.CertFile, KeyFile: serving.KeyFile}
		c.RPC.Auth = append(c.RPC.Auth, &listener.SPIFFEAuth{CAFile: serving.CAFile})
		c.OperatorReaderServices = []string{peertls.AppURI}
	})
	_, err := service.notifications.ListSubscriptions(bearing(t, sandboxToken), &notificationspb.ListSubscriptionsRequest{})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("diagnostic reader admitted bearer: %v", err)
	}
	for _, attempt := range []struct {
		name   string
		uri    string
		bearer bool
		want   codes.Code
	}{
		{"granted App", peertls.AppURI, false, codes.OK},
		{"ungranted service", peertls.ActionsURI, false, codes.PermissionDenied},
		{"mixed bearer cannot rescue ungranted peer", peertls.ActionsURI, true, codes.Unauthenticated},
	} {
		t.Run(attempt.name, func(t *testing.T) {
			leaf := ca.Issue(t, attempt.uri)
			security, err := (&peertls.ClientTLS{
				CAFile: leaf.CAFile, ServerURI: peertls.NotificationsURI,
				CertFile: leaf.CertFile, KeyFile: leaf.KeyFile, ClientURI: attempt.uri,
			}).Credentials()
			if err != nil {
				t.Fatal(err)
			}
			conn, err := grpc.NewClient(service.rpcAddress, grpc.WithTransportCredentials(security))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
			defer cancel()
			if attempt.bearer {
				ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+sandboxToken)
			}
			caller := notificationspb.NewNotificationsClient(conn)
			stream, err := caller.WatchSubscriptions(ctx, &notificationspb.WatchSubscriptionsRequest{SessionId: uuid.NewString()})
			if err == nil {
				_, err = stream.Recv()
			}
			if status.Code(err) != attempt.want {
				t.Fatalf("service diagnostics: got %v, want %v", err, attempt.want)
			}
			if attempt.uri == peertls.AppURI {
				_, err = caller.ListSubscriptions(ctx, &notificationspb.ListSubscriptionsRequest{})
				if status.Code(err) != codes.PermissionDenied {
					t.Fatalf("diagnostics grant admitted owner method: %v", err)
				}
			}
		})
	}
}
