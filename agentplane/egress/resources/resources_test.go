package resources

import (
	"fmt"
	"strings"
	"testing"

	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/rules/egress_rulespb"
	"google.golang.org/protobuf/proto"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
)

func credential(source *policypb.EgressCredentialSpec_Source, targets ...*policypb.EgressCredentialSpec_Target) *policypb.EgressCredential {
	return &policypb.EgressCredential{Identity: &policypb.PolicyResourceIdentity{Name: "github-pat", Uid: "uid-github"}, Spec: &policypb.EgressCredentialSpec{Description: "d", Source: source, Targets: targets}}
}

var (
	bearer       = &policypb.EgressCredentialSpec_Target{Method: "schemeToken", Header: "Authorization", Scheme: "Bearer"}
	secretSource = &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_SecretRef{SecretRef: &policypb.EgressCredentialSpec_Source_SecretKeyRef{Name: "pat", Key: "token"}}}
)

func accountSource(namespace, name string) *policypb.EgressCredentialSpec_Source {
	return &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_KubernetesServiceAccount_{KubernetesServiceAccount: &policypb.EgressCredentialSpec_Source_KubernetesServiceAccount{Namespace: namespace, Name: name}}}
}

func TestCredentialFromAPISources(t *testing.T) {
	for name, tc := range map[string]struct {
		source *policypb.EgressCredentialSpec_Source
		want   *policypb.EgressCredentialSpec_Source
	}{
		"secret":  {secretSource, &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_SecretRef{SecretRef: &policypb.EgressCredentialSpec_Source_SecretKeyRef{Name: "pat", Key: "token"}}}},
		"account": {accountSource("accounts", "shared.diagnostics"), &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_KubernetesServiceAccount_{KubernetesServiceAccount: &policypb.EgressCredentialSpec_Source_KubernetesServiceAccount{Namespace: "accounts", Name: "shared.diagnostics"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := CredentialFromAPI(credential(tc.source, bearer))
			if err != nil || !proto.Equal(got.Source, tc.want) || got.UID != "uid-github" || got.Placeholder() != "agentplane-credential-github-pat" {
				t.Fatalf("got %#v, %v", got, err)
			}
		})
	}
}

func TestCredentialFromAPITargets(t *testing.T) {
	for name, tc := range map[string]struct {
		target *policypb.EgressCredentialSpec_Target
		want   *egressrulespb.Target
	}{
		"whole value":    {&policypb.EgressCredentialSpec_Target{Method: "wholeValue", Header: "X-Api-Key"}, &egressrulespb.Target{Method: egressrulespb.Target_METHOD_WHOLE_VALUE, Header: proto.String("X-Api-Key")}},
		"scheme token":   {bearer, &egressrulespb.Target{Method: egressrulespb.Target_METHOD_SCHEME_TOKEN, Header: proto.String("Authorization"), Scheme: proto.String("Bearer")}},
		"basic username": {&policypb.EgressCredentialSpec_Target{Method: "basicUsername", Header: "Authorization"}, &egressrulespb.Target{Method: egressrulespb.Target_METHOD_BASIC_USERNAME, Header: proto.String("Authorization")}},
		"basic password": {&policypb.EgressCredentialSpec_Target{Method: "basicPassword", Header: "Authorization"}, &egressrulespb.Target{Method: egressrulespb.Target_METHOD_BASIC_PASSWORD, Header: proto.String("Authorization")}},
		"basic whole":    {&policypb.EgressCredentialSpec_Target{Method: "basicWhole", Header: "Authorization"}, &egressrulespb.Target{Method: egressrulespb.Target_METHOD_BASIC_WHOLE, Header: proto.String("Authorization")}},
		"json field":     {&policypb.EgressCredentialSpec_Target{Method: "jsonField", Field: "password"}, &egressrulespb.Target{Method: egressrulespb.Target_METHOD_JSON_FIELD, Field: proto.String("password")}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := CredentialFromAPI(credential(secretSource, tc.target))
			if err != nil || !proto.Equal(got.Targets[0], tc.want) {
				t.Fatalf("got %#v, %v", got.Targets, err)
			}
		})
	}
}

func TestCredentialFromAPIRefusesWhatItDoesNotUnderstand(t *testing.T) {
	noDescription := credential(secretSource, bearer)
	noDescription.Spec.Description = ""
	noName := credential(secretSource, bearer)
	noName.Identity.Name = ""
	for name, value := range map[string]*policypb.EgressCredential{
		"no name": noName, "no description": noDescription, "no source": credential(nil, bearer), "no targets": credential(secretSource),
		"nil target":                credential(secretSource, nil),
		"scheme without scheme":     credential(secretSource, &policypb.EgressCredentialSpec_Target{Method: "schemeToken", Header: "Authorization"}),
		"scheme on basic":           credential(secretSource, &policypb.EgressCredentialSpec_Target{Method: "basicWhole", Header: "Authorization", Scheme: "Bearer"}),
		"header on json":            credential(secretSource, &policypb.EgressCredentialSpec_Target{Method: "jsonField", Header: "X", Field: "password"}),
		"field on header":           credential(secretSource, &policypb.EgressCredentialSpec_Target{Method: "wholeValue", Header: "X", Field: "password"}),
		"json without field":        credential(secretSource, &policypb.EgressCredentialSpec_Target{Method: "jsonField"}),
		"unknown method":            credential(secretSource, &policypb.EgressCredentialSpec_Target{Method: "bearer", Header: "X"}),
		"no header":                 credential(secretSource, &policypb.EgressCredentialSpec_Target{Method: "wholeValue"}),
		"invalid namespace":         credential(accountSource("Accounts", "diagnostics"), bearer),
		"invalid name":              credential(accountSource("accounts", "a:b"), bearer),
		"account in json":           credential(accountSource("accounts", "diagnostics"), &policypb.EgressCredentialSpec_Target{Method: "jsonField", Field: "token"}),
		"account in another header": credential(accountSource("accounts", "diagnostics"), &policypb.EgressCredentialSpec_Target{Method: "schemeToken", Header: "X-Token", Scheme: "Bearer"}),
		"account with two targets":  credential(accountSource("accounts", "diagnostics"), bearer, &policypb.EgressCredentialSpec_Target{Method: "basicPassword", Header: "Authorization"}),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := CredentialFromAPI(value); err == nil {
				t.Fatal("converted")
			}
		})
	}
}

func TestJSONFieldLimitCountsUTF8Bytes(t *testing.T) {
	for _, tc := range []struct {
		field string
		valid bool
	}{
		{strings.Repeat("é", 128), true},
		{strings.Repeat("é", 129), false},
	} {
		_, err := CredentialFromAPI(credential(secretSource, &policypb.EgressCredentialSpec_Target{Method: "jsonField", Field: tc.field}))
		if (err == nil) != tc.valid {
			t.Fatalf("field of %d bytes: %v", len(tc.field), err)
		}
	}
}

func TestParseRuleRefusesABlanketThatSubstitutesOrReachesIn(t *testing.T) {
	for _, hosts := range [][]string{{"*"}, {"api.github.com", "*"}} {
		for _, rule := range []policyapi.Rule{
			{Hosts: hosts, CredentialRef: &policyapi.CredentialRef{Name: "github-pat"}},
			{Hosts: hosts, ClusterInternal: true},
		} {
			if _, err := ParseRule(rule); err == nil {
				t.Fatalf("parsed %#v", rule)
			}
		}
	}
	if _, err := ParseRule(policyapi.Rule{}); err == nil {
		t.Fatal("a rule needs hosts")
	}
}

func TestParseRuleKeepsAbsentDistinctFromEmpty(t *testing.T) {
	rule, err := ParseRule(policyapi.Rule{Hosts: []string{"a.test"}, Methods: []string{}, Paths: nil})
	if err != nil {
		t.Fatal(err)
	}
	if rule.Methods == nil || rule.Paths != nil {
		t.Fatalf("an empty method list admits none and an absent path list admits any: %#v", rule)
	}
}

func TestPathGlob(t *testing.T) {
	for _, tc := range []struct {
		pattern, path string
		want          bool
	}{
		{"/repos/*/contents", "/repos/a/contents", true},
		{"/repos/*/contents", "/repos/a/b/contents", false},
		{"/repos/**", "/repos/a/b/c", true},
		{"/repos/**", "/repos", false},
		{"/repos/**/contents", "/repos/a/b/contents", true},
		{"/user", "/user?x=1", true},
		{"/user", "/users", false},
		{"/**", "/anything/at/all", true},
		{"/a.b", "/axb", false},
	} {
		if got := NewPathGlob(tc.pattern).Matches(tc.path); got != tc.want {
			t.Errorf("%q against %q: got %v", tc.pattern, tc.path, got)
		}
	}
}

func TestSecretValueIsNotPrinted(t *testing.T) {
	secret := NewSecret("pat", map[string]string{"token": "real-value"})
	if got := fmt.Sprintf("%v %+v %#v", secret, secret, secret); strings.Contains(got, "real-value") {
		t.Fatalf("printed the value: %s", got)
	}
}
