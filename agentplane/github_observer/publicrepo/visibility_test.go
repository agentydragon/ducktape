package publicrepo

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// gitHubStub answers every lookup with status and body and counts the lookups.
type gitHubStub struct {
	t      *testing.T
	status int
	body   string
	calls  atomic.Int32
}

func (s *gitHubStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.calls.Add(1)
	if r.Header.Get("Authorization") != "" {
		s.t.Error("visibility lookup used credentials")
	}
	if s.status == http.StatusFound {
		http.Redirect(w, r, "/repos/test-owner/test-public", http.StatusFound)
		return
	}
	w.WriteHeader(s.status)
	if _, err := w.Write([]byte(s.body)); err != nil {
		s.t.Error(err)
	}
}

func serve(t *testing.T, handler http.Handler) *Visibility {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	visibility, err := NewVisibility(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return visibility
}

func TestGitHubsAnswersMapToVisibility(t *testing.T) {
	for name, test := range map[string]struct {
		status int
		body   string
		public bool
	}{
		"public":       {status: http.StatusOK, body: `{"private": false}`, public: true},
		"not found":    {status: http.StatusNotFound, public: false},
		"private":      {status: http.StatusOK, body: `{"private": true}`},
		"no private":   {status: http.StatusOK, body: `{}`},
		"private null": {status: http.StatusOK, body: `{"private": null}`},
		"not JSON":     {status: http.StatusOK, body: `<html>`},
		"rate limited": {status: http.StatusForbidden},
		"server error": {status: http.StatusInternalServerError},
		"bad gateway":  {status: http.StatusBadGateway},
		"redirected":   {status: http.StatusFound},
	} {
		t.Run(name, func(t *testing.T) {
			stub := &gitHubStub{t: t, status: test.status, body: test.body}
			public, err := serve(t, stub).IsPublic(t.Context(), "test-owner", "test-repo")
			wantUnavailable := test.status != http.StatusNotFound && !test.public
			if wantUnavailable != errors.Is(err, ErrVisibilityUnavailable) || public != test.public {
				t.Errorf("public %v, error %v", public, err)
			}
			if calls := stub.calls.Load(); calls != 1 {
				t.Errorf("%d lookups; a redirect is not followed", calls)
			}
		})
	}
}

func TestAnUnreachableGitHubIsUnavailable(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	visibility, err := NewVisibility(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := visibility.IsPublic(t.Context(), "test-owner", "test-repo"); !errors.Is(err, ErrVisibilityUnavailable) {
		t.Errorf("error %v", err)
	}
}

func TestPreviouslyPublicRepositoryRequiresFreshEvidence(t *testing.T) {
	stub := &gitHubStub{t: t, status: http.StatusOK, body: `{"private":false}`}
	visibility := serve(t, stub)
	if ok, err := visibility.IsPublic(t.Context(), "test-owner", "test-repo"); !ok || err != nil {
		t.Fatalf("initial lookup: %t, %v", ok, err)
	}
	stub.status = http.StatusNotFound
	if ok, err := visibility.IsPublic(t.Context(), "test-owner", "test-repo"); ok || err != nil {
		t.Fatalf("after becoming private: %t, %v", ok, err)
	}
}

func TestAFailedLookupIsNotReused(t *testing.T) {
	stub := &gitHubStub{t: t, status: http.StatusInternalServerError}
	visibility := serve(t, stub)
	for range 2 {
		if _, err := visibility.IsPublic(t.Context(), "test-owner", "test-repo"); !errors.Is(err, ErrVisibilityUnavailable) {
			t.Fatalf("error %v", err)
		}
	}
	if calls := stub.calls.Load(); calls != 2 {
		t.Errorf("%d lookups", calls)
	}
}

func TestACallerGivingUpLeavesTheLookupToTheOthers(t *testing.T) {
	// Room for a second lookup, so one would be counted rather than wedge.
	arrived, release := make(chan struct{}, 2), make(chan struct{})
	var calls atomic.Int32
	visibility := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		arrived <- struct{}{}
		<-release
		if _, err := w.Write([]byte(`{"private": false}`)); err != nil {
			t.Error(err)
		}
	}))

	ctx, cancel := context.WithCancel(t.Context())
	gaveUp := make(chan error)
	go func() {
		_, err := visibility.IsPublic(ctx, "test-owner", "test-repo")
		gaveUp <- err
	}()
	<-arrived
	cancel()
	if err := <-gaveUp; !errors.Is(err, ErrVisibilityUnavailable) || !errors.Is(err, context.Canceled) {
		t.Fatalf("the caller that gave up: %v", err)
	}
	// A second cancelled caller joins the pending lookup rather than starting another.
	if _, err := visibility.IsPublic(ctx, "TEST-OWNER", "test-repo"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled caller: %v", err)
	}
	close(release)

	if calls := calls.Load(); calls != 1 {
		t.Errorf("%d lookups", calls)
	}
}

func TestEachNameIsOnePathSegment(t *testing.T) {
	paths := make(chan string, 1)
	visibility := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths <- r.URL.EscapedPath()
		w.WriteHeader(http.StatusNotFound)
	}))
	if _, err := visibility.IsPublic(t.Context(), "Test-Owner/x", "../Test-Repo"); err != nil {
		t.Fatal(err)
	}
	if path, want := <-paths, "/repos/test-owner%2Fx/..%2Ftest-repo"; path != want {
		t.Errorf("asked for %s, not %s", path, want)
	}
}

func TestVisibilityRPC(t *testing.T) {
	stub := &gitHubStub{t: t, status: http.StatusOK, body: `{"private":false}`}
	s := Server{Visibility: serve(t, stub)}
	repo := &readspb.Repository{Owner: "acme", Name: ".."}
	if _, err := s.GetRepositoryVisibility(t.Context(), &readspb.GetRepositoryVisibilityRequest{Repository: repo}); status.Code(err) != codes.InvalidArgument || stub.calls.Load() != 0 {
		t.Fatalf("invalid target: %v, calls %d", err, stub.calls.Load())
	}
	repo.Name = "project"
	for _, tc := range []struct {
		http   int
		public bool
		code   codes.Code
	}{
		{http.StatusOK, true, codes.OK}, {http.StatusNotFound, false, codes.OK}, {http.StatusForbidden, false, codes.Unavailable},
	} {
		stub.status = tc.http
		v, err := s.GetRepositoryVisibility(t.Context(), &readspb.GetRepositoryVisibilityRequest{Repository: repo})
		if v.GetPublic() != tc.public || status.Code(err) != tc.code {
			t.Errorf("HTTP %d: %v, %v", tc.http, v, err)
		}
	}
}
