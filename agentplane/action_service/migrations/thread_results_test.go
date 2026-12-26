package migrations

import "testing"

func TestVerifiedReply(t *testing.T) {
	for _, tc := range []struct {
		method, raw string
		verified    bool
	}{
		{"read_thread", `{"messages":[{"body":"a\u0000b"}],"thread":{"last_change":"9007199254740993"}}`, true},
		{"read_message", `{"message":{"message_id":"id","body":"hello"}}`, true},
		{"post_message", `{"message":{"revision":"1"}}`, true},
		{"edit_message", `{"message":{"revision":"2"}}`, true},
		{"read_thread", `{"messages":[]}`, false},
		{"read_thread", `{"thread":{"lastChange":"5"}}`, false},
		{"read_message", `{"message":{"position":9007199254740993}}`, false},
		{"post_message", `{"message":{"body":"one","body":"two"}}`, false},
		{"edit_message", `{"retired":"field"}`, false},
		{"retired", `{}`, false},
	} {
		if got := verifiedReply([]byte(tc.raw), threadResponse(tc.method)) != nil; got != tc.verified {
			t.Errorf("%s %s: verified=%v, want %v", tc.method, tc.raw, got, tc.verified)
		}
	}
}
