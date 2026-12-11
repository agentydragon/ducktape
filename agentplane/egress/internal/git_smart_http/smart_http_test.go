package gitsmarthttp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReceivePackAuthorization(t *testing.T) {
	empty := strings.Repeat("0", 40)
	old := strings.Repeat("a", 40)
	next := strings.Repeat("b", 40)
	command := func(oldID, newID, ref string) string {
		return oldID + " " + newID + " " + ref
	}
	packet := func(line string) string { return fmt.Sprintf("%04x%s", len(line)+4, line) }
	create := command(empty, next, "refs/heads/agent/team/work")
	update := command(old, next, "refs/heads/agent/update")
	ok := func(_ context.Context, ref, oldID, newID string) error {
		if ref != "refs/heads/agent/update" || oldID != old || newID != next {
			t.Fatalf("unexpected ancestry check: %q %q %q", ref, oldID, newID)
		}
		return nil
	}
	for _, tc := range []struct {
		name, body string
		confirm    ConfirmFastForward
		deleteRef  bool
		want       bool
	}{
		{"create nested branch", packet(create+"\x00 report-status-v2 side-band-64k agent=git/2.50") + "0000PACK", nil, false, true},
		{"verified update", packet(update) + "0000PACK", ok, false, true},
		{"no verifier", packet(update) + "0000PACK", nil, false, false},
		{"non-fast-forward", packet(update) + "0000PACK", func(context.Context, string, string, string) error { return errors.New("diverged") }, false, false},
		{"mixed push", packet(create) + packet(command(old, next, "refs/heads/main")) + "0000PACK", nil, false, false},
		{"tag", packet(command(empty, next, "refs/tags/agent/x")) + "0000PACK", nil, false, false},
		{"delete", packet(command(old, empty, "refs/heads/agent/x")) + "0000", nil, false, false},
		{"permitted deletion", packet(command(old, empty, "refs/heads/agent/x")) + "0000", nil, true, true},
		{"delete main", packet(command(old, empty, "refs/heads/main")) + "0000", nil, true, false},
		{"two zero IDs", packet(command(empty, empty, "refs/heads/agent/x")) + "0000", nil, true, false},
		{"shallow prelude", packet("shallow "+old) + packet(create) + "0000PACK", nil, false, true},
		{"shallow only", packet("shallow "+old) + "0000", nil, false, false},
		{"malformed shallow", packet("shallow invalid") + packet(create) + "0000PACK", nil, false, false},
		{"late shallow", packet(create) + packet("shallow "+old) + "0000PACK", nil, false, false},

		{"push options", packet(create+"\x00 push-options") + "0000", nil, false, false},
		{"truncated", packet(create) + "000", nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := AuthorizeReceivePack(t.Context(), strings.NewReader(tc.body), []PushPermission{
				{Refs: "refs/heads/agent/*", Create: true, FastForward: true, Delete: tc.deleteRef},
			}, tc.confirm)
			if (err == nil) != tc.want {
				t.Fatalf("authorization err = %v, want allowed %v", err, tc.want)
			}
			if !tc.want {
				if body != nil {
					t.Fatal("denied push returned a body to forward")
				}
				return
			}
			forwarded, err := io.ReadAll(body)
			if err != nil || string(forwarded) != tc.body {
				t.Fatalf("forwarded = %q, err = %v", forwarded, err)
			}
		})
	}
}

func TestSmartHTTPDiscoveryIsServiceSpecific(t *testing.T) {
	p := SmartHTTPPolicy{RepositoryURL: "https://forge.example/team/repo.git", Fetch: true}
	for _, tc := range []struct {
		suffix string
		want   bool
	}{
		{"/info/refs?service=git-upload-pack", true},
		{"/info/refs?service=git-receive-pack", false},
		{"/info/refs", false},
		{"/info/refs?service=git-upload-pack&service=git-receive-pack", false},
	} {
		req := httptest.NewRequest(http.MethodGet, p.RepositoryURL+tc.suffix, nil)
		if _, err := p.Authorize(req, nil); (err == nil) != tc.want {
			t.Errorf("%s: err = %v, want allowed %v", tc.suffix, err, tc.want)
		}
	}
}

func TestSmartHTTPRequestEncoding(t *testing.T) {
	p := SmartHTTPPolicy{
		RepositoryURL: "https://forge.example/team/repo.git", Fetch: true,
		Push: []PushPermission{{Refs: "refs/heads/agent/*", Create: true}},
	}
	for _, tc := range []struct {
		name, service string
		encodings     []string
		allowed       bool
	}{
		{"unencoded fetch", "git-upload-pack", nil, true},
		{"gzip fetch", "git-upload-pack", []string{"gzip"}, true},
		{"gzip is case insensitive", "git-upload-pack", []string{"GZip"}, true},
		{"multiple encodings", "git-upload-pack", []string{"gzip, br"}, false},
		{"repeated headers", "git-upload-pack", []string{"gzip", "gzip"}, false},
		{"empty encoding", "git-upload-pack", []string{""}, false},
		{"gzip push", "git-receive-pack", []string{"gzip"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, p.RepositoryURL+"/"+tc.service, strings.NewReader("body"))
			req.Header.Set("Content-Type", "application/x-"+tc.service+"-request")
			for _, encoding := range tc.encodings {
				req.Header.Add("Content-Encoding", encoding)
			}
			body, err := p.Authorize(req, nil)
			if tc.allowed {
				if err != nil || body != req.Body {
					t.Fatalf("fetch should relay the original body: err=%v", err)
				}
			} else if !errors.Is(err, ErrContentEncoding) || body != nil {
				t.Fatalf("expected encoding refusal without a body, got err=%v", err)
			}
		})
	}
}
