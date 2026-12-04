package identitystore

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sync/atomic"
	"testing"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	kubeschema "k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// This test-only adapter lets both authorities exercise the same existing verifier. Production
// readers are moved separately, through PolicyService.
type migratedRegistrations struct {
	client.Reader
	store *Store
}

func (r migratedRegistrations) Get(ctx context.Context, key client.ObjectKey, object client.Object, _ ...client.GetOption) error {
	row, err := r.store.WorkloadRegistration(ctx, key.Namespace, key.Name)
	if errors.Is(err, ErrRegistrationNotFound) {
		return apierrors.NewNotFound(kubeschema.GroupResource{Resource: "workloadcredentials"}, key.Name)
	}
	if err != nil {
		return err
	}
	*object.(*workloadapi.WorkloadCredential) = *row.Record
	return nil
}

type fixtureIdentityUID struct{ uid string }

func (i *fixtureIdentityUID) GetIdentityUID(_ context.Context, name string) (string, bool, error) {
	return i.uid, name == "agent" && i.uid != "", nil
}

func TestExistingLeafResolvesThroughMigrationAndDatabaseResume(t *testing.T) {
	store, _ := openMigrated(t)
	ctx := t.Context()
	subject, err := store.Create(ctx, "agent", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	subjectUID := subject.UID.String()
	live := fixtureRegistration(t, "runner", firstUID, subjectUID, true)
	standing := fixtureRegistration(t, "standing", "00000000-0000-0000-0000-000000000003", "", false)
	revoked := fixtureRegistration(t, "already-revoked", "00000000-0000-0000-0000-000000000004", subjectUID, true)

	scheme := runtime.NewScheme()
	if err := workloadapi.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	mismatch := fixtureRegistration(t, "binding-already-left", "00000000-0000-0000-0000-000000000006", subjectUID, true)
	originalSpec := *mismatch.Spec.DeepCopy()
	mismatch.Spec.Binding, mismatch.Spec.Pod = nil, nil
	native := fake.NewClientBuilder().WithScheme(scheme).WithObjects(live, standing, mismatch).Build()
	identity := &fixtureIdentityUID{uid: subjectUID}
	newResolver := func(records client.Reader) *resolver.Resolver {
		t.Helper()
		r, err := resolver.New(records, []string{live.Namespace}, identity)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	fromKubernetes := newResolver(native)
	fromPostgres := newResolver(migratedRegistrations{store: store})
	issuer := transporttesting.NewCA(t)
	makeLeaf := func(uri string) (*x509.Certificate, tls.Certificate) {
		t.Helper()
		files := issuer.IssueWithUsage(t, uri, x509.ExtKeyUsageClientAuth)
		pair, err := tls.LoadX509KeyPair(files.CertFile, files.KeyFile)
		if err != nil {
			t.Fatal(err)
		}
		certificate, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		return certificate, pair
	}
	leaf, keyPair := makeLeaf(live.Status.URI)
	standalone, _ := makeLeaf(standing.Status.URI)
	oldLeaf, _ := makeLeaf(revoked.Status.URI)
	staleBindingLeaf, _ := makeLeaf(mismatch.Status.URI)
	// Keep one TLS endpoint and client configuration while selecting a different source.
	var selected atomic.Pointer[resolver.Resolver]
	selected.Store(fromKubernetes)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		peer, err := selected.Load().Resolve(req.Context(), req.TLS.PeerCertificates[0])
		if err != nil {
			http.Error(w, "registration not accepted", http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, string(peer.Subject.UID))
	}))
	caPEM, err := os.ReadFile(issuer.RootFile)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("fixture CA bundle is empty")
	}
	server.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool}
	server.StartTLS()
	t.Cleanup(server.Close)
	transport := server.Client().Transport.(*http.Transport)
	transport.TLSClientConfig.Certificates = []tls.Certificate{keyPair}
	call := func(wantCode int) {
		t.Helper()
		// A new TCP/TLS connection uses the same client certificate, URL and trust roots.
		transport.CloseIdleConnections()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatalf("reconnect: %v", err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != wantCode ||
			(wantCode == http.StatusOK && string(body) != subjectUID) {
			t.Fatalf("authenticated request status = %d, body = %q, error = %v", response.StatusCode, body, err)
		}
	}
	call(http.StatusOK)
	before, err := fromKubernetes.Resolve(ctx, leaf)
	if err != nil {
		t.Fatalf("original certificate before migration: %v", err)
	}
	refuse := func(r *resolver.Resolver, leaf *x509.Certificate, want error) {
		t.Helper()
		if _, err := r.Resolve(ctx, leaf); !errors.Is(err, want) {
			t.Fatalf("credential admission error = %v, want %v", err, want)
		}
	}
	refuse(fromKubernetes, oldLeaf, resolver.ErrRefused)
	refuse(fromKubernetes, staleBindingLeaf, resolver.ErrRefused)
	if err := store.ImportFrozenWorkloadRegistrations(ctx, 1, "test-resource-version", []*workloadapi.WorkloadCredential{live, standing, mismatch}); err != nil {
		t.Fatal(err)
	}
	row, err := store.WorkloadRegistration(ctx, mismatch.Namespace, mismatch.Name)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateWorkloadRegistration(ctx, 2, mismatch.Namespace, mismatch.Name, row.Version, originalSpec); err != nil {
		t.Fatal(err)
	}
	confirm := func() {
		t.Helper()
		got, err := fromPostgres.Resolve(ctx, leaf)
		if err != nil || !reflect.DeepEqual(got, before) {
			t.Fatalf("original certificate resolved differently: before=%+v, after=%+v, error=%v", before, got, err)
		}
		refuse(fromPostgres, oldLeaf, resolver.ErrRefused)
		refuse(fromPostgres, staleBindingLeaf, resolver.ErrRefused)
	}
	selected.Store(fromPostgres)
	call(http.StatusOK)
	confirm()
	identity.uid = "00000000-0000-0000-0000-000000000005"
	refuse(fromPostgres, leaf, resolver.ErrRefused)
	if peer, err := fromPostgres.Resolve(ctx, standalone); err != nil || string(peer.Subject.UID) != identity.uid {
		t.Fatalf("standing certificate no longer follows the Identity name: %+v, %v", peer, err)
	}
	identity.uid = subjectUID
	if _, err := store.FreezeWorkloadRegistrations(ctx, 2); err != nil {
		t.Fatal(err)
	}
	refuse(fromPostgres, leaf, resolver.ErrUnavailable)
	call(http.StatusForbidden)
	if err := store.ResumeWorkloadRegistrations(ctx, 3); err != nil {
		t.Fatal(err)
	}
	confirm()
	call(http.StatusOK)
}
