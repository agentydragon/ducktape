package facts

import (
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
)

func TestProjectWebhookFacts(t *testing.T) {
	sha := strings.Repeat("a", 40)
	before := strings.Repeat("b", 40)
	for _, tc := range []struct{ event, body, want string }{
		{
			"issue_comment",
			`{
				"action":"created","state":"unrelated","installation":{"id":11,"secret":"omit"},
				"repository":{"id":100,"full_name":"owner/repo","private":true},
				"issue":{"number":7,"title":"Title","body":"issue text","pull_request":{"url":"pr/7","large":"omit"},"unknown":"omit"},
				"comment":{"id":9,"body":"original comment text","html_url":"comment/9","user":{"id":3,"login":"alice","email":"omit"},"unknown":"omit"},
				"sender":{"id":4,"login":"bob","email":"omit"},"unknown":"complete raw body"
			}`,
			`{
				"action":"created","repository":{"id":100,"full_name":"owner/repo"},
				"issue":{"number":7,"title":"Title","body":"issue text","pull_request":{"url":"pr/7"}},
				"comment":{"id":9,"body":"original comment text","html_url":"comment/9","user":{"id":3,"login":"alice"}},
				"sender":{"id":4,"login":"bob"}
			}`,
		},
		{
			"status",
			`{"sha":"` + sha + `","context":"ci/test","state":"failure","description":"tests failed","target_url":"https://github.test/run/1","unknown":"omit"}`,
			`{"sha":"` + sha + `","context":"ci/test","state":"failure","description":"tests failed","target_url":"https://github.test/run/1"}`,
		},
		{
			"push",
			`{"ref":"refs/heads/main","before":"` + before + `","after":"` + sha + `","created":false,"deleted":false,"state":"unrelated",
				"head_commit":{"id":"` + sha + `","message":"update","author":{"name":"Alice","email":"omit","username":"alice"}}}`,
			`{"ref":"refs/heads/main","before":"` + before + `","after":"` + sha + `","created":false,"deleted":false,
				"head_commit":{"id":"` + sha + `","message":"update","author":{"name":"Alice","username":"alice"}}}`,
		},
		{
			"workflow_job",
			`{"action":"completed","repository":{"id":100,"full_name":"owner/repo"},"workflow_job":{
				"id":21,"run_id":22,"head_sha":"` + sha + `","status":"completed","conclusion":"failure","labels":["linux"],
				"steps":[{"number":1,"name":"test","status":"completed","conclusion":"failure","internal":"omit"}],"unknown":"omit"}}`,
			`{"action":"completed","repository":{"id":100,"full_name":"owner/repo"},"workflow_job":{
				"id":21,"run_id":22,"head_sha":"` + sha + `","status":"completed","conclusion":"failure","labels":["linux"],
				"steps":[{"number":1,"name":"test","status":"completed","conclusion":"failure"}]}}`,
		},
		{
			"pull_request",
			`{"action":"synchronize","repository":{"id":100,"full_name":"owner/repo"},"pull_request":{
				"id":2,"number":7,"title":"Update","body":"details","unknown":"omit","labels":[{"name":"bug","url":"omit"}],
				"head":{"sha":"` + sha + `","ref":"feature","repo":{"id":200,"full_name":"fork/repo","private":true,"secret":"omit"}},
				"base":{"sha":"` + before + `","ref":"main","repo":{"id":100,"full_name":"owner/repo","private":true}}}}`,
			`{"action":"synchronize","repository":{"id":100,"full_name":"owner/repo"},"pull_request":{
				"id":2,"number":7,"title":"Update","body":"details","labels":[{"name":"bug"}],
				"head":{"sha":"` + sha + `","ref":"feature","repo":{"id":200,"full_name":"fork/repo"}},
				"base":{"sha":"` + before + `","ref":"main","repo":{"id":100,"full_name":"owner/repo"}}}}`,
		},
		{
			"status",
			`{"branches":[
				{"name":"main","commit":{"private":"omit"}},
				{"name":"dev","commit":{"sha":"abc","url":"link","private":"omit"}},
				{"name":"release","commit":"malformed"},null,{}]}`,
			`{"branches":[{"name":"main"},{"name":"dev","commit":{"sha":"abc","url":"link"}},{"name":"release"}]}`,
		},
		{
			"check_run",
			`{"check_run":{"id":9007199254740993,"pull_requests":[
				{"number":1,"head":{"unknown":"omit"}},
				{"number":2,"head":{"ref":"dev","sha":"abc","repo":{"id":42,"full_name":"o/r","private":true}}}]}}`,
			`{"check_run":{"id":9007199254740993,"pull_requests":[{"number":1},
				{"number":2,"head":{"ref":"dev","sha":"abc","repo":{"id":42,"full_name":"o/r"}}}]}}`,
		},
	} {
		t.Run(tc.event, func(t *testing.T) {
			got, err := Project(tc.event, []byte(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			jsonassert.RequireEqual(t, got, []byte(tc.want))
		})
	}
}

func TestProjectRejectsUnknownEventAndNonObject(t *testing.T) {
	for _, tc := range []struct {
		event string
		body  []byte
	}{{"not_supported", []byte(`{}`)}, {"issue_comment", []byte(`[]`)}, {"push", []byte(`null`)}} {
		if _, err := Project(tc.event, tc.body); err == nil {
			t.Errorf("Project(%q, %s) succeeded", tc.event, tc.body)
		}
	}
}
