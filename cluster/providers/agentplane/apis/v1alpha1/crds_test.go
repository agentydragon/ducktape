package v1alpha1_test

import (
	"maps"
	"reflect"
	"strings"
	"testing"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
	"github.com/agentydragon/ducktape/agentplane/proto/resourceproto"
	"github.com/agentydragon/ducktape/cluster/providers/crdtest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type object = map[string]any

type admission struct {
	client client.Client
	kind   string
}

func (a admission) check(t *testing.T, name string, fields, policies object, valid bool) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		resource := crdtest.Resource("agentplane.m.allegedly.works/v1alpha1", a.kind, name, fields)
		if policies != nil {
			resource.Object["spec"].(object)["referencePolicies"] = policies
		}
		err := a.client.Create(t.Context(), resource)
		if !valid {
			crdtest.RequireInvalid(t, err)
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		spec := resource.Object["spec"].(object)
		if got := spec["forProvider"]; !reflect.DeepEqual(got, fields) {
			t.Errorf("forProvider changed during admission: got %#v, want %#v", got, fields)
		}
		if a.kind == "PolicySet" {
			// Admission retains authoring names. Model the provider's UID substitution
			// on a copy before checking the service wire format.
			params := resource.DeepCopy().Object["spec"].(object)["forProvider"].(object)
			for _, raw := range params["grants"].([]any) {
				for _, permission := range raw.(object) {
					value, _ := permission.(object)
					if ref, ok := value["credentialRef"].(object); ok {
						delete(ref, "name")
						if _, ok := ref["uid"]; !ok {
							ref["uid"] = "3b1c0f1e-7a52-4f0c-9d52-2d7a54f0b2a1"
						}
					}
				}
			}
			typed, err := resourceproto.Encode(params, &resourcepb.PolicySetSpec{})
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range typed.Grants {
				if err := grants.Check(g); err != nil {
					t.Fatal(err)
				}
				if policy := g.GetAutoApprove(); policy != nil {
					if err := grants.CheckAction(policy); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		if got := spec["referencePolicies"]; policies != nil && !reflect.DeepEqual(got, policies) {
			t.Errorf("referencePolicies changed during admission: got %#v, want %#v", got, policies)
		}
	})
}

func TestAdmission(t *testing.T) {
	c := crdtest.Start(t).Client
	action := object{"autoApprove": object{
		"actions":        object{"test_group": object{"names": []any{"test_action"}}},
		"argumentSchema": object{"properties": object{"testArgument": object{"type": "string"}}, "required": []any{"testArgument"}},
	}}
	for _, tc := range []struct {
		kind           string
		valid, invalid object
	}{
		{"Identity", object{"description": "A test agent"}, object{"description": ""}},
		{"StandingWorkloadRegistration", object{"identityName": "test-agent", "identityUid": "identity-uid"}, object{"identityName": ""}},
		{"PolicySet", object{"grants": []any{action}}, object{"rules": []any{object{"type": "egress", "hosts": []any{"example.com"}}}}},
		{"StoragePool", object{"kubernetes": object{"storageClass": "ssd"}, "ceilingBytes": int64(0)}, object{"kubernetes": object{"storageClass": "ssd"}, "ceilingBytes": int64(-1)}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			a := admission{c, tc.kind}
			a.check(t, "valid", tc.valid, nil, true)
			a.check(t, "invalid", tc.invalid, nil, false)
		})
	}
	t.Run("IdentityOIDCLogin", func(t *testing.T) {
		a := admission{c, "Identity"}
		check := func(name string, login object, valid bool) {
			a.check(t, name, object{"description": "Test OIDC Identity", "oidcLogin": login}, nil, valid)
		}
		check("oidc-login", object{"issuer": "https://login.test.example", "subject": "test-subject"}, true)
		check("oidc-login-missing-issuer", object{"subject": "test-subject"}, false)
		check("oidc-login-empty-subject", object{"issuer": "https://login.test.example", "subject": ""}, false)
	})
	t.Run("Volume", func(t *testing.T) {
		a := admission{c, "Volume"}
		params := object{
			"uid": "f5f27373-290a-4d82-a6a6-b6a6b7940e20", "poolUid": "a70c430b-b085-4670-acbc-80c3b6e96b43",
			"identityUid": "5bc0ca01-67bd-421c-8359-a8942840715d", "purpose": "Workspace",
			"layout": "DirectoryTree", "capacityBytes": int64(4096),
		}
		a.check(t, "workspace", params, nil, true)
		for _, bad := range []struct {
			name, field string
			value       any
		}{
			{"bad-pool-uid", "poolUid", "test-pool"},
			{"missing-owner", "identityUid", nil},
			{"zero-uid", "uid", "00000000-0000-0000-0000-000000000000"},
			{"zero-capacity", "capacityBytes", int64(0)},
			{"bad-purpose", "purpose", "Scratch"},
			{"bad-layout", "layout", "Tmpfs"},
		} {
			fields := maps.Clone(params)
			if bad.value == nil {
				delete(fields, bad.field)
			} else {
				fields[bad.field] = bad.value
			}
			a.check(t, bad.name, fields, nil, false)
		}
		for key, value := range map[string]any{
			"uid": "84ac406c-2288-4e65-b67b-2cbbae06a787", "poolUid": "5e2487e4-d040-4126-b885-77b6c8e6624d",
			"identityUid": "914ac13d-db38-4a58-a44d-08fcf68dbf7f", "purpose": "HarnessStore",
			"layout": "BlockFilesystem", "capacityBytes": int64(8192),
		} {
			t.Run("immutable-"+key, func(t *testing.T) {
				cr := crdtest.Resource("agentplane.m.allegedly.works/v1alpha1", "Volume", "immutable-"+strings.ToLower(key), maps.Clone(params))
				if err := c.Create(t.Context(), cr); err != nil {
					t.Fatal(err)
				}
				cr.Object["spec"].(object)["forProvider"].(object)[key] = value
				crdtest.RequireInvalid(t, c.Update(t.Context(), cr))
			})
		}
	})
	t.Run("EgressCredential", func(t *testing.T) { checkCredentials(t, admission{c, "EgressCredential"}) })
	t.Run("PolicySetGrants", func(t *testing.T) { checkGrants(t, admission{c, "PolicySet"}) })
	t.Run("PolicyBinding", func(t *testing.T) { checkBindings(t, admission{c, "PolicyBinding"}) })
	workload := admission{c, "StandingWorkloadRegistration"}
	fields := object{"identityName": "test-agent"}
	workload.check(t, "identity-resolution", fields, object{"identity": object{"resolve": "Always"}}, true)
	workload.check(t, "invalid-identity-resolution", fields, object{"identity": object{"resolve": "Sometimes"}}, false)
}

func checkCredentials(t *testing.T, a admission) {
	token := object{"name": "api-token", "key": "token"}
	secret := object{"secretRef": token}
	bearer := object{"method": "schemeToken", "header": "Authorization", "scheme": "Bearer"}
	whole := object{"method": "wholeValue", "header": "Authorization"}
	check := func(name string, valid bool, source object, targets ...any) {
		a.check(t, name, object{"description": "API token", "source": source, "targets": targets}, nil, valid)
	}
	sa := func(namespace, name string) object {
		return object{"kubernetesServiceAccount": object{"namespace": namespace, "name": name}}
	}
	check("secret", true, secret, bearer)
	check("service-account", true, sa("accounts", "diagnostics"), bearer)
	check("empty-source", false, object{}, bearer)
	check("authenticated-workload", false, object{"authenticatedWorkloadToken": object{}}, bearer)
	check("projected-workload", false, object{"projectedWorkloadToken": object{"audience": "kubernetes"}}, bearer)
	both := sa("accounts", "diagnostics")
	both["secretRef"] = token
	check("both-sources", false, both, bearer)

	for _, tc := range []struct {
		name   string
		valid  bool
		target object
	}{
		{"whole", true, whole},
		{"bearer", true, bearer},
		{"basic-username", true, object{"method": "basicUsername", "header": "Authorization"}},
		{"basic-password", true, object{"method": "basicPassword", "header": "Authorization"}},
		{"basic-whole", true, object{"method": "basicWhole", "header": "Authorization"}},
		{"json", true, object{"method": "jsonField", "field": "password"}},
		{"max-field", true, object{"method": "jsonField", "field": strings.Repeat("f", 256)}},
		{"missing-field", false, object{"method": "jsonField"}},
		{"json-header", false, object{"method": "jsonField", "field": "password", "header": "Authorization"}},
		{"json-scheme", false, object{"method": "jsonField", "field": "password", "scheme": "Bearer"}},
		{"empty-field", false, object{"method": "jsonField", "field": ""}},
		{"long-field", false, object{"method": "jsonField", "field": strings.Repeat("f", 257)}},
		{"whole-scheme", false, object{"method": "wholeValue", "header": "Authorization", "scheme": "Bearer"}},
		{"whole-field", false, object{"method": "wholeValue", "field": "password"}},
		{"missing-scheme", false, object{"method": "schemeToken", "header": "Authorization"}},
		{"unknown-method", false, object{"method": "unknownMethod", "header": "Authorization"}},
	} {
		check(tc.name, tc.valid, secret, tc.target)
	}

	// An account source substitutes the proxy's own bearer, so only that target is valid.
	account := sa("accounts", "shared-diagnostics")
	check("account-bearer", true, account, bearer)
	check("account-lowercase", true, account, object{"method": "schemeToken", "header": "authorization", "scheme": "bearer"})
	check("account-whole", false, account, whole)
	check("account-json", false, account, object{"method": "jsonField", "field": "token"})
	check("account-header", false, account, object{"method": "schemeToken", "header": "X-Token", "scheme": "Bearer"})
	check("account-duplicate", false, account, bearer, bearer)
	check("account-namespace", false, sa("Accounts", "shared-diagnostics"), bearer)
	check("account-name", false, sa("accounts", "a:b"), bearer)
	check("account-missing-name", false, object{"kubernetesServiceAccount": object{"namespace": "accounts"}}, bearer)
	mixed := maps.Clone(account)
	mixed["secretRef"] = token
	check("account-secret", false, mixed, bearer)

	complete := object{"description": "API token", "source": secret, "targets": []any{bearer}}
	a.check(t, "complete", complete, nil, true)
	for key, empty := range (object{"description": "", "targets": []any{}}) {
		fields := maps.Clone(complete)
		fields[key] = empty
		a.check(t, "empty-"+key, fields, nil, false)
	}
	for key := range complete {
		fields := maps.Clone(complete)
		delete(fields, key)
		a.check(t, "missing-"+key, fields, nil, false)
	}
}

func checkGrants(t *testing.T, a admission) {
	typed := object{"g": object{"names": []any{"a"}}}
	approve := object{"actions": typed, "exactActions": object{}}
	session := object{"operations": []any{"OPERATION_READ"}, "targetIdentity": object{"uid": "3b1c0f1e-7a52-4f0c-9d52-2d7a54f0b2a1"}}
	const volumePoolUID = "18a3ce80-7aa0-4538-9f78-7c1f4de972e8"
	volume := object{"operations": []any{"OPERATION_CREATE", "OPERATION_DELETE"}, "poolUids": []any{volumePoolUID}}
	a.check(t, "typed", object{"grants": []any{
		object{"http": object{"hosts": []any{"api.example.com"}}},
		object{"autoApprove": approve},
		object{"autoApprove": object{"actions": typed, "homeAssistantEntityControl": object{
			"entities": object{"light.office": object{"services": []any{"turn_on", "turn_off"}}},
		}}},
		object{"session": session},
		object{"volume": volume},
		object{"readStoragePoolInventory": object{}},
		object{"llmRoute": object{"names": []any{"test-provider/test-shape/test-route"}}},
		object{"admin": object{"services": []any{"SERVICE_ENVIRONMENTS", "SERVICE_HISTORY"}}},
		object{"autoApprove": object{"actions": typed, "argumentSchema": object{"type": "object"}}},
	}}, nil, true)
	a.check(t, "empty", object{"grants": []any{}}, nil, false)
	for name, grant := range map[string]object{
		"no-permission":         {},
		"two-permissions":       {"session": session, "autoApprove": approve},
		"volume-and-session":    {"volume": volume, "session": session},
		"volume-no-pool":        {"volume": object{"operations": []any{"OPERATION_DELETE"}, "poolUids": []any{}}},
		"volume-duplicate-pool": {"volume": object{"operations": []any{"OPERATION_DELETE"}, "poolUids": []any{volumePoolUID, volumePoolUID}}},
		"volume-named-pool":     {"volume": object{"operations": []any{"OPERATION_CREATE"}, "poolUids": []any{"pool-name"}}},
		"volume-read":           {"volume": object{"operations": []any{"OPERATION_READ"}, "poolUids": []any{volumePoolUID}}},
		"wrong-operation":       {"session": object{"operations": []any{"OPERATION_RESUME"}, "targetIdentity": session["targetIdentity"]}},
		"two-evaluators":        {"autoApprove": object{"actions": typed, "exactActions": object{}, "argumentSchema": object{}}},
		"legacy-action-array":   {"autoApprove": object{"actions": object{"g": []any{"a"}}, "exactActions": object{}}},
		"empty-names":           {"autoApprove": object{"actions": object{"g": object{"names": []any{}}}, "exactActions": object{}}},
		"empty-entities":        {"autoApprove": object{"actions": typed, "homeAssistantEntityControl": object{}}},
		"missing-actions":       {"autoApprove": object{"exactActions": object{}}},
		"missing-evaluator":     {"autoApprove": object{"actions": typed}},
		"admin-with-session":    {"admin": object{"services": []any{"SERVICE_SESSIONS"}}, "session": session},
		"no-admin-services":     {"admin": object{"services": []any{}}},
		"repeat-admin-service":  {"admin": object{"services": []any{"SERVICE_EGRESS", "SERVICE_EGRESS"}}},
		"unknown-admin-service": {"admin": object{"services": []any{"SERVICE_OTHER"}}},
		"no-routes":             {"llmRoute": object{"names": []any{}}},
		"repeated-route":        {"llmRoute": object{"names": []any{"test-route", "test-route"}}},
		"route-whitespace":      {"llmRoute": object{"names": []any{"test route"}}},
	} {
		a.check(t, name, object{"grants": []any{grant}}, nil, false)
	}

	check := func(name string, valid bool, grant object) {
		a.check(t, name, object{"grants": []any{grant}}, nil, valid)
	}
	action := func(kind string, scope object) object {
		return object{"autoApprove": object{"actions": typed, kind: scope}}
	}
	environment := func(operations []any, targets ...any) object {
		return object{"environment": object{"operations": operations, "environments": targets}}
	}
	const uid = "3b1c0f1e-7a52-4f0c-9d52-2d7a54f0b2a1"
	pinnedIdentity := object{"uid": uid}
	pinnedEnvironment := object{"uid": "43ef2d7a-43b4-45c9-ad87-9a2e9f26c606"}

	hosts := []any{"api.example.com"}
	worker := object{"name": "worker"}
	self := object{"boundIdentity": object{"self": true}}
	unpinned := object{"environment": worker}
	resume := []any{"OPERATION_RESUME"}
	bind := []any{"OPERATION_BIND_SESSION"}

	credential := object{"name": "token"}
	check("extension-method", true, object{"http": object{"hosts": hosts, "methods": []any{"M-SEARCH"}}})
	check("invalid-method", false, object{"http": object{"hosts": hosts, "methods": []any{"BAD METHOD"}}})
	check("git", true, object{"git": object{"credentialRef": credential, "repository": object{"repositoryUrl": "https://github.com/example/repo.git", "fetch": true}}})
	check("git-push", true, object{"git": object{"credentialRef": credential, "repository": object{"repositoryUrl": "https://github.com/example/repo.git", "push": []any{object{"refs": "refs/heads/agent/*", "operations": []any{"OPERATION_CREATE", "OPERATION_FORCE_PUSH", "OPERATION_DELETE"}}}}}})
	check("github-own", true, object{"github": object{"credentialRef": credential, "repository": object{"repository": "example/repo", "credentialPrincipalId": "123", "pullRequests": object{"editOwn": true, "closeOwn": true}, "stacks": object{"append": true, "memberHeadRefs": []any{"refs/heads/agent/*"}}}}})
	check("github-no-heads", false, object{"github": object{"credentialRef": credential, "repository": object{"repository": "example/repo", "credentialPrincipalId": "123", "stacks": object{"append": true}}}})
	check("github", true, object{"github": object{"credentialRef": credential, "repository": object{"repository": "example/repo", "stacks": object{"read": true}}}})
	check("postgres", true, object{"postgres": object{"credentialRef": credential, "endpoint": object{"host": "db.example.com", "port": int64(5432), "databases": []any{"db"}, "username": "reader"}}})
	for name, profile := range map[string]any{"null-profile": nil, "profile": "calling-identity", "empty-profile": "", "wildcard-profile": "*"} {
		policy := maps.Clone(approve)
		policy["executionProfileId"] = profile
		check(name, profile == nil || profile == "calling-identity", object{"autoApprove": policy})
	}
	check("schema-extension", true, action("argumentSchema", object{"type": "object", "x-extension": object{"keep": true}}))
	check("repository", true, action("githubRepository", object{"owner": "owner", "repository": "repo"}))
	check("public-repository", true, action("githubPublicRepository", object{}))
	entities := object{"light.office": object{"services": []any{"turn_on"}}}
	check("entities", true, action("homeAssistantEntityControl", object{"entities": entities}))
	check("legacy-entity-array", false, action("homeAssistantEntityControl", object{"entities": object{"light.office": []any{"turn_on"}}}))
	check("missing-repository", false, action("githubRepository", object{"owner": "owner"}))
	check("missing-entities", false, action("homeAssistantEntityControl", object{}))
	check("environment-and-identity", true, environment(resume, object{"environment": pinnedEnvironment, "boundIdentity": pinnedIdentity}))
	check("unpinned-identity", false, environment(resume, object{"boundIdentity": worker}))
	check("pinned-identity", true, environment(resume, object{"boundIdentity": pinnedIdentity}))
	check("self", true, environment(resume, self))
	check("bind-self", true, environment(bind, self))
	check("read", true, environment([]any{"OPERATION_READ"}, object{"environment": pinnedEnvironment}))
	check("multiple-operations", true, environment([]any{"OPERATION_READ", "OPERATION_RESUME", "OPERATION_BIND_SESSION", "OPERATION_SUSPEND", "OPERATION_CONFIGURE"}, object{"environment": pinnedEnvironment, "boundIdentity": pinnedIdentity}))
	check("multiple-targets", true, environment(resume, object{"environment": pinnedEnvironment}, self))

	check("invalid-host", false, object{"http": object{"hosts": []any{"*example.com"}}})
	check("wildcard-credential", false, object{"http": object{"hosts": []any{"*"}, "credentialRef": credential}})
	check("wildcard-internal", false, object{"http": object{"hosts": []any{"*"}, "clusterInternal": true}})
	check("malformed-uid", false, environment(resume, object{"environment": object{"uid": "dev-1"}}))
	check("missing-environments", false, object{"environment": object{"operations": resume}})
	check("missing-operations", false, object{"environment": object{"environments": []any{unpinned}}})
	check("unpinned-environment", false, environment(resume, unpinned))
	check("send", false, environment([]any{"OPERATION_SEND_MESSAGE"}, unpinned))
	check("unpinned-bind", false, environment(bind, unpinned))
	check("unpinned-resume-bind", false, environment([]any{"OPERATION_RESUME", "OPERATION_BIND_SESSION"}, unpinned))
	check("environment-delete", true, environment([]any{"OPERATION_DELETE"}, self, object{"environment": pinnedEnvironment}))
	check("environment-create-self", true, environment([]any{"OPERATION_CREATE"}, self))
	check("environment-create-pinned-identity", false, environment([]any{"OPERATION_CREATE"}, object{"boundIdentity": pinnedIdentity}))
	check("environment-create-pinned-environment", false, environment([]any{"OPERATION_CREATE"}, object{"environment": pinnedEnvironment, "boundIdentity": object{"self": true}}))
	check("empty-environment", false, environment(resume, object{}))
	check("empty-environment", false, environment(resume, object{"environment": object{}}))
	check("empty-identity", false, environment(resume, object{"boundIdentity": object{}}))
	check("self-uid", false, environment(resume, object{"boundIdentity": object{"self": true, "uid": uid}}))
	sessionTarget := func(operations []any, target object) object {
		return object{"session": object{"operations": operations, "targetIdentity": target}}
	}
	create := []any{"OPERATION_CREATE"}
	check("session-self-create", true, sessionTarget(create, object{"self": true}))
	check("session-send", true, sessionTarget([]any{"OPERATION_SEND_INBOX_MESSAGE"}, object{"uid": uid}))
	check("session-every-operation", true, sessionTarget([]any{"OPERATION_READ", "OPERATION_CONTROL", "OPERATION_CREATE", "OPERATION_SEND_INBOX_MESSAGE"}, object{"uid": uid}))
	check("session-self-send", false, sessionTarget([]any{"OPERATION_SEND_INBOX_MESSAGE"}, object{"self": true}))
	check("session-self-read", false, sessionTarget([]any{"OPERATION_CREATE", "OPERATION_READ"}, object{"self": true}))
	check("session-self-uid", false, sessionTarget(create, object{"self": true, "uid": uid}))
	check("session-name-only", false, sessionTarget(create, object{"name": "worker"}))
	check("session-no-target", false, sessionTarget(create, object{}))
	egress := object{"http": object{"hosts": hosts, "credentialRef": object{"name": "token", "uid": uid}}}
	policies := object{"credentials": object{"token": object{"resolve": "Always"}}}
	a.check(t, "resolved-credential", object{"grants": []any{egress}}, policies, true)
}

func checkBindings(t *testing.T, a admission) {
	account := object{"namespace": "test", "name": "test-workload"}
	identity := object{"identityName": "test-agent"}
	sets := []any{object{"name": "basic"}}
	for _, tc := range []struct {
		name    string
		valid   bool
		subject object
	}{
		{"service-account", false, account},
		{"legacy-identity-name", false, object{"identity": object{"name": "test-agent"}}},
		{"lookup", true, identity},
		{"empty-lookup", false, object{"identityName": ""}},
		{"lookup-and-pin", false, object{"identityName": "test-agent", "identity": object{"uid": "11111111-1111-4111-8111-111111111111"}}},
		{"lookup-and-all", false, object{"identityName": "test-agent", "allIdentities": true}},
		{"all", true, object{"allIdentities": true}},
		{"all-false", false, object{"allIdentities": false}},
		{"all-identity", false, object{"allIdentities": true, "identity": object{"uid": "11111111-1111-4111-8111-111111111111"}}},
		{"empty-subject", false, object{}},
		{"missing-uid", false, object{"identity": object{}}},
	} {
		a.check(t, tc.name, object{"subject": tc.subject, "policySetRefs": sets}, nil, tc.valid)
	}
	pin := object{"uid": "11111111-1111-4111-8111-111111111111"}
	a.check(t, "direct-pins", object{"subject": object{"identity": pin}, "policySetRefs": []any{pin}}, nil, true)
	a.check(t, "empty-refs", object{"subject": identity, "policySetRefs": []any{}}, nil, false)
	a.check(t, "missing-subject", object{"policySetRefs": sets}, nil, false)
	a.check(t, "missing-sets", object{"subject": identity}, nil, false)
	a.check(t, "empty-sets", object{"subject": identity, "policySetRefs": []any{}}, nil, false)
	a.check(t, "empty-set-name", object{"subject": identity, "policySetRefs": []any{object{"name": ""}}}, nil, false)
	fields := object{"subject": identity, "policySetRefs": sets}
	a.check(t, "identity-resolution", fields, object{
		"identity":   object{"resolve": "IfNotPresent"},
		"policySets": object{"basic": object{"resolve": "Always"}},
	}, true)
	a.check(t, "invalid-reference-policy", fields, object{"policySets": object{"basic": object{"resolve": "Sometimes"}}}, false)
}
