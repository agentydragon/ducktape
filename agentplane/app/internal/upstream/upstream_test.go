package upstream

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestForwardHTTPForwardsOnlyAllowlistedHeaders(t *testing.T) {
	var forwarded *http.Request
	upstream := NewHandlerUpstream(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { forwarded = r }))
	request := httptest.NewRequest(http.MethodPost, "/upstream/test.v1.Items/Update?dry_run=true", nil)
	request.Header.Set("Accept", "application/proto")
	request.Header.Set("Content-Type", "application/proto")
	request.Header.Set("Connect-Protocol-Version", "1")
	request.Header.Set("User-Agent", strings.Repeat("x", 301))
	request.Header.Set("Cookie", "browser-cookie")
	request.Header.Set("Authorization", "browser-credential")
	request.Header.Set("X-Secret", "secret")
	if err := upstream.ForwardHTTP(httptest.NewRecorder(), request, request.Context(), "operator-token"); err != nil {
		t.Fatal(err)
	}
	if forwarded.Method != http.MethodPost || forwarded.URL.Path != request.URL.Path || forwarded.URL.RawQuery != "dry_run=true" {
		t.Errorf("forwarded request = %s %s?%s", forwarded.Method, forwarded.URL.Path, forwarded.URL.RawQuery)
	}
	want := http.Header{
		"Accept": {"application/proto"}, "Content-Type": {"application/proto"}, "User-Agent": {strings.Repeat("x", 300)},
		"Connect-Protocol-Version": {"1"}, "Authorization": {"Bearer operator-token"}, "Accept-Encoding": {"identity"},
	}
	if !reflect.DeepEqual(forwarded.Header, want) {
		t.Errorf("forwarded headers = %v, want %v", forwarded.Header, want)
	}
}
