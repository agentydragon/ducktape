package controller

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/agentydragon/ducktape/cluster/providers/attic/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/attic/internal/attic"
)

type fakeAttic struct {
	remote       *attic.CacheConfig
	created      []attic.CreateRequest
	patches      []attic.Patch
	deleted      []string
	requestNames []string
	err          error
}

func (f *fakeAttic) Get(_ context.Context, name string) (*attic.CacheConfig, error) {
	f.requestNames = append(f.requestNames, name)
	return f.remote, f.err
}

func (f *fakeAttic) Create(_ context.Context, name string, request attic.CreateRequest) error {
	f.requestNames = append(f.requestNames, name)
	f.created = append(f.created, request)
	return f.err
}

func (f *fakeAttic) Configure(_ context.Context, _ string, patch attic.Patch) error {
	f.patches = append(f.patches, patch)
	return f.err
}

func (f *fakeAttic) Delete(_ context.Context, name string) error {
	f.deleted = append(f.deleted, name)
	return f.err
}

func newCache() *v1alpha1.Cache {
	cr := &v1alpha1.Cache{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-cache", Namespace: "test"},
		Spec: v1alpha1.CacheSpec{ForProvider: v1alpha1.CacheParameters{
			IsPublic:              true,
			Priority:              41,
			StoreDir:              "/nix/store",
			UpstreamCacheKeyNames: []string{"cache.nixos.org-1"},
		}},
	}
	meta.SetExternalName(cr, "fake-external")
	return cr
}

func matchingRemote() *attic.CacheConfig {
	return &attic.CacheConfig{
		PublicKey:             "fake-external:cHVi",
		SubstituterEndpoint:   "https://fake.example/fake-external",
		APIEndpoint:           "https://fake.example/",
		IsPublic:              true,
		StoreDir:              "/nix/store",
		Priority:              41,
		UpstreamCacheKeyNames: []string{"cache.nixos.org-1"},
	}
}

func newKube(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := v1alpha1.SchemeBuilder.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func TestObserveAbsent(t *testing.T) {
	api := &fakeAttic{}
	got, err := (&external{api: api}).Observe(context.Background(), newCache())
	if err != nil || got.ResourceExists {
		t.Fatalf("got %+v, %v", got, err)
	}
	if !reflect.DeepEqual(api.requestNames, []string{"fake-external"}) {
		t.Fatalf("observed %v; the external name must select the cache", api.requestNames)
	}
}

func TestObserveUpToDatePublishesStatus(t *testing.T) {
	cr := newCache()
	cr.Spec.ForProvider.UpstreamCacheKeyNames = []string{"b", "a"}
	remote := matchingRemote()
	remote.UpstreamCacheKeyNames = []string{"a", "b"}
	got, err := (&external{api: &fakeAttic{remote: remote}}).Observe(context.Background(), cr)
	if err != nil || !got.ResourceExists || !got.ResourceUpToDate {
		t.Fatalf("got %+v, %v", got, err)
	}
	want := v1alpha1.CacheObservation{PublicKey: remote.PublicKey, SubstituterEndpoint: remote.SubstituterEndpoint, APIEndpoint: remote.APIEndpoint}
	if cr.Status.AtProvider != want {
		t.Fatalf("status = %+v", cr.Status.AtProvider)
	}
	if !cr.Status.GetCondition(xpv2.TypeReady).Equal(xpv2.Available()) {
		t.Fatal("an up-to-date cache must be Available")
	}
}

func TestObserveMutableDrift(t *testing.T) {
	for name, mutate := range map[string]func(*attic.CacheConfig){
		"isPublic": func(c *attic.CacheConfig) { c.IsPublic = false },
		"priority": func(c *attic.CacheConfig) { c.Priority = 40 },
		"upstream": func(c *attic.CacheConfig) { c.UpstreamCacheKeyNames = nil },
	} {
		t.Run(name, func(t *testing.T) {
			remote := matchingRemote()
			mutate(remote)
			got, err := (&external{api: &fakeAttic{remote: remote}}).Observe(context.Background(), newCache())
			if err != nil || !got.ResourceExists || got.ResourceUpToDate {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestObserveImmutableDriftIsAnError(t *testing.T) {
	remote := matchingRemote()
	remote.StoreDir = "/other/store"
	_, err := (&external{api: &fakeAttic{remote: remote}}).Observe(context.Background(), newCache())
	var drift *ImmutableDriftError
	if !errors.As(err, &drift) || drift.Field != "storeDir" || drift.Remote != "/other/store" {
		t.Fatalf("err = %v", err)
	}
}

func TestObserveDeletingSkipsDrift(t *testing.T) {
	cr := newCache()
	now := metav1.Now()
	cr.DeletionTimestamp = &now
	remote := matchingRemote()
	remote.StoreDir = "/other/store"
	got, err := (&external{api: &fakeAttic{remote: remote}}).Observe(context.Background(), cr)
	if err != nil || !got.ResourceExists {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestObservePropagatesServerErrors(t *testing.T) {
	boom := errors.New("fake server error")
	if _, err := (&external{api: &fakeAttic{err: boom}}).Observe(context.Background(), newCache()); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateWithoutKeypair(t *testing.T) {
	api := &fakeAttic{}
	if _, err := (&external{kube: newKube(t), api: api}).Create(context.Background(), newCache()); err != nil {
		t.Fatal(err)
	}
	want := []attic.CreateRequest{{IsPublic: true, StoreDir: "/nix/store", Priority: 41, UpstreamCacheKeyNames: []string{"cache.nixos.org-1"}}}
	if !reflect.DeepEqual(api.created, want) {
		t.Fatalf("created = %+v", api.created)
	}
}

func TestCreateWithKeypairFromSecret(t *testing.T) {
	cr := newCache()
	cr.Spec.ForProvider.KeypairSecretRef = &xpv2.LocalSecretKeySelector{LocalSecretReference: xpv2.LocalSecretReference{Name: "fake-keys"}, Key: "fake-key"}
	kube := newKube(t, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-keys", Namespace: "test"},
		Data:       map[string][]byte{"fake-key": []byte("fake-external:ZmFrZQ==\n")},
	})
	api := &fakeAttic{}
	if _, err := (&external{kube: kube, api: api}).Create(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if len(api.created) != 1 || api.created[0].Keypair == nil || *api.created[0].Keypair != "fake-external:ZmFrZQ==" {
		t.Fatalf("created = %+v", api.created)
	}
}

func TestCreateKeypairErrorsCreateNothing(t *testing.T) {
	cr := newCache()
	cr.Spec.ForProvider.KeypairSecretRef = &xpv2.LocalSecretKeySelector{LocalSecretReference: xpv2.LocalSecretReference{Name: "fake-keys"}, Key: "fake-key"}
	empty := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "fake-keys", Namespace: "test"}, Data: map[string][]byte{"fake-key": []byte(" \n")}}
	otherNamespace := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "fake-keys", Namespace: "other"}, Data: map[string][]byte{"fake-key": []byte("x:y")}}
	for name, kube := range map[string]client.Client{"missing": newKube(t), "empty": newKube(t, empty), "other namespace": newKube(t, otherNamespace)} {
		t.Run(name, func(t *testing.T) {
			api := &fakeAttic{}
			if _, err := (&external{kube: kube, api: api}).Create(context.Background(), cr); err == nil || len(api.created) != 0 {
				t.Fatalf("err = %v, created = %v", err, api.created)
			}
		})
	}
}

func TestUpdatePatchesOnlyChangedFields(t *testing.T) {
	remote := matchingRemote()
	remote.Priority = 40
	api := &fakeAttic{remote: remote}
	if _, err := (&external{api: api}).Update(context.Background(), newCache()); err != nil {
		t.Fatal(err)
	}
	priority := int32(41)
	if want := []attic.Patch{{Priority: &priority}}; !reflect.DeepEqual(api.patches, want) {
		t.Fatalf("patches = %+v", api.patches)
	}
}

func TestUpdateRefusesImmutableDriftAndAbsence(t *testing.T) {
	remote := matchingRemote()
	remote.StoreDir = "/other/store"
	api := &fakeAttic{remote: remote}
	_, err := (&external{api: api}).Update(context.Background(), newCache())
	var drift *ImmutableDriftError
	if !errors.As(err, &drift) || len(api.patches) != 0 {
		t.Fatalf("err = %v, patches = %v", err, api.patches)
	}
	api = &fakeAttic{}
	if _, err := (&external{api: api}).Update(context.Background(), newCache()); err == nil || len(api.patches) != 0 {
		t.Fatalf("err = %v, patches = %v", err, api.patches)
	}
}

func TestDelete(t *testing.T) {
	api := &fakeAttic{}
	if _, err := (&external{api: api, allowDelete: true}).Delete(context.Background(), newCache()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(api.deleted, []string{"fake-external"}) {
		t.Fatalf("deleted = %v", api.deleted)
	}
}

func TestDeleteRefusedWhenDeploymentDisallowsIt(t *testing.T) {
	api := &fakeAttic{}
	if _, err := (&external{api: api}).Delete(context.Background(), newCache()); !errors.Is(err, ErrRemoteDeleteDisabled) {
		t.Fatalf("err = %v", err)
	}
	if len(api.deleted) != 0 {
		t.Fatalf("remote cache destroyed: %v", api.deleted)
	}
}

func credentialsSecret(namespace string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-credentials", Namespace: namespace},
		Data:       map[string][]byte{"fake-key": []byte("ZmFrZQ==")},
	}
}

func providerConfig(secretNamespace string) *v1alpha1.ProviderConfig {
	return &v1alpha1.ProviderConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-config", Namespace: "test"},
		Spec: v1alpha1.ProviderConfigSpec{
			ServerURL: "http://fake.example:8080",
			Credentials: v1alpha1.ProviderCredentials{
				Source: xpv2.CredentialsSourceSecret,
				CommonCredentialSelectors: xpv2.CommonCredentialSelectors{SecretRef: &xpv2.SecretKeySelector{
					SecretReference: xpv2.SecretReference{Name: "fake-credentials", Namespace: secretNamespace}, Key: "fake-key",
				}},
			},
		},
	}
}

func TestProviderSettings(t *testing.T) {
	ref := &xpv2.ProviderConfigReference{Kind: v1alpha1.ProviderConfigKind, Name: "fake-config"}
	url, key, err := providerSettings(context.Background(), newKube(t, providerConfig("test"), credentialsSecret("test")), "test", ref)
	if err != nil || url != "http://fake.example:8080" || string(key) != "ZmFrZQ==" {
		t.Fatalf("got %q, %q, %v", url, key, err)
	}

	cluster := &v1alpha1.ClusterProviderConfig{ObjectMeta: metav1.ObjectMeta{Name: "fake-cluster-config"}, Spec: providerConfig("test").Spec}
	clusterRef := &xpv2.ProviderConfigReference{Kind: v1alpha1.ClusterProviderConfigKind, Name: "fake-cluster-config"}
	if _, _, err := providerSettings(context.Background(), newKube(t, cluster, credentialsSecret("test")), "test", clusterRef); err != nil {
		t.Fatal(err)
	}
}

func TestProviderSettingsCredentialErrors(t *testing.T) {
	ref := &xpv2.ProviderConfigReference{Kind: v1alpha1.ProviderConfigKind, Name: "fake-config"}
	notSecret := providerConfig("test")
	notSecret.Spec.Credentials.Source = xpv2.CredentialsSourceNone
	noSecretRef := providerConfig("test")
	noSecretRef.Spec.Credentials.SecretRef = nil
	for name, tc := range map[string]struct {
		ref     *xpv2.ProviderConfigReference
		objects []client.Object
	}{
		"no reference":          {nil, nil},
		"unsupported kind":      {&xpv2.ProviderConfigReference{Kind: "Other", Name: "x"}, nil},
		"missing config":        {ref, []client.Object{credentialsSecret("test")}},
		"other namespace":       {ref, []client.Object{providerConfig("other"), credentialsSecret("other")}},
		"not a Secret source":   {ref, []client.Object{notSecret}},
		"no secretRef":          {ref, []client.Object{noSecretRef}},
		"missing Secret":        {ref, []client.Object{providerConfig("test")}},
		"missing key in Secret": {ref, []client.Object{providerConfig("test"), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "fake-credentials", Namespace: "test"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := providerSettings(context.Background(), newKube(t, tc.objects...), "test", tc.ref); err == nil {
				t.Fatal("credential error not reported")
			}
		})
	}
}
