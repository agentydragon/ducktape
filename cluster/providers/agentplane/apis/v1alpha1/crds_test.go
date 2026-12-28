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
		if a.kind == "PolicySet" && fields["grants"] != nil {
			typed, err := resourceproto.Encode(spec["forProvider"], &resourcepb.PolicySetSpec{})
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range typed.Grants {
				if err := grants.Check(g); err != nil {
					t.Fatal(err)
				}
				if policy := g.GetAutoApprove(); policy != nil {
					if _, err := grants.TypedAction(policy); err != nil {
						t.Fatal(err)
					}
				}
			}
		} else if a.kind == "PolicySet" {
			decl, err := resourceproto.Encode(spec["forProvider"], &resourcepb.PolicySetDeclaration{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := grants.Compile(decl); err != nil {
				t.Fatalf("admitted PolicySet cannot compile: %v", err)
			}
		}
		if got := spec["referencePolicies"]; policies != nil && !reflect.DeepEqual(got, policies) {
			t.Errorf("referencePolicies changed during admission: got %#v, want %#v", got, policies)
		}
	})
}

func TestAdmission(t *testing.T) {
	c := crdtest.Start(t).Client
	action := object{
		"type": "action_auto_approve",
		"policy": object{
			"type": "argument_schema", "actions": object{"testGroup": []any{"testAction"}},
			"schema": object{"properties": object{"testArgument": object{"type": "string"}}, "required": []any{"testArgument"}},
		},
	}
	pod := object{"spec": object{"containers": []any{object{"name": "test-runtime", "image": "test-image:1"}}}}
	volume := object{"name": "test-state", "claim": object{}, "layout": object{"type": "DirectoryTree"}}
	for _, tc := range []struct {
		kind           string
		valid, invalid object
	}{
		{"Identity", object{"description": "A test agent"}, object{"description": ""}},
		{"StandingWorkloadRegistration", object{"identityName": "test-agent", "identityUid": "identity-uid"}, object{"identityName": ""}},
		{"PolicySet", object{"rules": []any{action}}, object{"rules": []any{object{"type": "egress"}}}},
		{"StoragePool", object{"kubernetes": object{"storageClass": "ssd"}, "ceilingBytes": int64(0)}, object{"kubernetes": object{"storageClass": "ssd"}, "ceilingBytes": int64(-1)}},
		{"EnvironmentTemplate", object{"pod": pod, "stateVolume": volume}, object{"pod": pod, "vm": object{}, "stateVolume": volume}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			a := admission{c, tc.kind}
			a.check(t, "valid", tc.valid, nil, true)
			a.check(t, "invalid", tc.invalid, nil, false)
		})
	}
	t.Run("EgressCredential", func(t *testing.T) { checkCredentials(t, admission{c, "EgressCredential"}) })
	t.Run("PolicySetRules", func(t *testing.T) { checkRules(t, admission{c, "PolicySet"}) })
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

func checkRules(t *testing.T, a admission) {
	approve := object{"actions": object{"g": []any{"a"}}, "exactActions": object{}}
	session := object{"operations": []any{"OPERATION_READ"}, "targetIdentity": object{"uid": "3b1c0f1e-7a52-4f0c-9d52-2d7a54f0b2a1"}}
	a.check(t, "typed", object{"grants": []any{
		object{"http": object{"hosts": []any{"api.example.com"}}},
		object{"autoApprove": approve},
		object{"autoApprove": object{"callerIdentity": object{}}},
		object{"session": session},
		object{"readStoragePoolInventory": object{}},
		object{"autoApprove": object{"actions": approve["actions"], "argumentSchema": object{"type": "object"}}},
	}}, nil, true)
	a.check(t, "mixed", object{"grants": []any{object{"session": session}}, "rules": []any{object{"type": "storage_pool", "operations": []any{"read"}}}}, nil, false)
	for name, grant := range map[string]object{
		"no-permission":     {},
		"two-permissions":   {"session": session, "autoApprove": approve},
		"wrong-operation":   {"session": object{"operations": []any{"OPERATION_RESUME"}, "targetIdentity": session["targetIdentity"]}},
		"two-evaluators":    {"autoApprove": object{"actions": approve["actions"], "exactActions": object{}, "argumentSchema": object{}}},
		"caller-actions":    {"autoApprove": object{"actions": approve["actions"], "callerIdentity": object{}}},
		"caller-profile":    {"autoApprove": object{"executionProfileId": "caller", "callerIdentity": object{}}},
		"missing-actions":   {"autoApprove": object{"exactActions": object{}}},
		"missing-evaluator": {"autoApprove": object{"actions": approve["actions"]}},
	} {
		a.check(t, name, object{"grants": []any{grant}}, nil, false)
	}

	check := func(name string, valid bool, rule object) {
		a.check(t, name, object{"rules": []any{rule}}, nil, valid)
	}
	action := func(kind string, fields object) object {
		policy := object{"type": kind, "actions": object{"g": []any{"a"}}}
		maps.Copy(policy, fields)
		return object{"type": "action_auto_approve", "policy": policy}
	}
	inbox := func(targets object) object {
		return object{"type": "session_inbox_access", "operations": []any{"send_message"}, "targets": targets}
	}
	environment := func(operations []any, targets ...any) object {
		return object{"type": "environment", "operations": operations, "environments": targets}
	}
	const uid = "3b1c0f1e-7a52-4f0c-9d52-2d7a54f0b2a1"
	pinned := object{"name": "dev-1", "uid": uid}
	role := object{"kind": "Role", "name": "reader"}
	hosts := []any{"api.example.com"}
	all := object{"allSandboxes": true}
	worker := object{"name": "worker"}
	self := object{"boundIdentity": object{"self": true}}
	unpinned := object{"sandbox": worker}
	resume := []any{"resume"}
	bind := []any{"bind_session"}

	check("role", false, object{"type": "kubernetes_role_binding", "role": role, "namespaces": []any{"team-a"}})
	check("cluster-role", false, object{"type": "kubernetes_cluster_role_binding", "clusterRole": "reader"})
	credential := object{"name": "token"}
	check("session", true, object{"type": "session_access", "operations": []any{"read"}, "targetIdentity": pinned})
	check("git", true, object{"type": "gitSmartHttp", "credentialRef": credential, "gitSmartHttp": object{"repositoryUrl": "https://github.com/example/repo.git", "fetch": true}})
	check("github", true, object{"type": "githubApi", "credentialRef": credential, "githubApi": object{"repository": "example/repo", "stacks": object{"read": true}}})
	check("postgres", true, object{"type": "postgres", "credentialRef": credential, "postgres": object{"host": "db.example.com", "port": int64(5432), "databases": []any{"db"}, "username": "reader"}})
	check("egress", true, object{"type": "egress", "hosts": hosts, "credentialRef": object{"name": "token"}, "clusterInternal": false})
	check("caller", true, object{"type": "action_auto_approve", "policy": object{"type": "caller_identity"}})
	check("caller-with-actions", false, action("caller_identity", nil))
	check("caller-with-profile", false, object{"type": "action_auto_approve", "policy": object{"type": "caller_identity", "executionProfileId": "caller"}})
	check("exact-without-actions", false, object{"type": "action_auto_approve", "policy": object{"type": "exact_actions"}})
	check("exact", true, action("exact_actions", nil))
	check("null-profile", true, action("exact_actions", object{"executionProfileId": nil}))
	check("profile", true, action("exact_actions", object{"executionProfileId": "calling-identity"}))
	check("schema-extension", true, action("argument_schema", object{"schema": object{"type": "object", "x-extension": object{"keep": true}}}))
	check("empty-schema", true, action("argument_schema", object{"schema": object{}}))
	check("repository", true, action("github_repository", object{"owner": "owner", "repository": "repo"}))
	check("public-repository", true, action("github_public_repository", nil))
	check("entities", true, action("home_assistant_entity_control", object{"entities": object{"light.office": []any{"turn_on"}}}))
	check("inbox-pinned", true, inbox(object{"sandboxes": []any{pinned}}))
	check("inbox-all", true, inbox(all))
	check("inbox-tags", true, inbox(object{"inboxTags": []any{"test-group"}, "sandboxes": []any{pinned}}))
	check("sandbox-and-identity", true, environment(resume, object{"sandbox": object{"name": "worker", "uid": uid}, "boundIdentity": worker}))
	check("identity", true, environment(resume, object{"boundIdentity": worker}))
	check("pinned-identity", true, environment(resume, object{"boundIdentity": pinned}))
	check("self", true, environment(resume, self))
	check("bind-self", true, environment(bind, self))
	check("read", true, environment([]any{"read"}, object{"sandbox": pinned}))
	check("pool-read", true, object{"type": "storage_pool", "operations": []any{"read"}})
	check("pool-missing-operation", false, object{"type": "storage_pool"})
	check("pool-control", false, object{"type": "storage_pool", "operations": []any{"control"}})
	check("pool-mixed", false, object{"type": "storage_pool", "operations": []any{"read", "create"}})
	check("pool-duplicate", false, object{"type": "storage_pool", "operations": []any{"read", "read"}})
	check("pool-selector", false, object{"type": "storage_pool", "operations": []any{"read"}, "environments": []any{self}})
	check("pool-host", false, object{"type": "storage_pool", "operations": []any{"read"}, "hosts": []any{"example.com"}})
	check("multiple-operations", true, environment([]any{"read", "resume", "bind_session"}, object{"sandbox": pinned, "boundIdentity": worker}))
	check("multiple-targets", true, environment(resume, object{"sandbox": pinned}, self))

	check("missing-policy", false, object{"type": "action_auto_approve"})
	check("invalid-host", false, object{"type": "egress", "hosts": []any{"*example.com"}})
	check("wildcard-credential", false, object{"type": "egress", "hosts": []any{"*"}, "credentialRef": object{"name": "token"}})
	check("wildcard-internal", false, object{"type": "egress", "hosts": []any{"*"}, "clusterInternal": true})
	check("exact-schema", false, action("exact_actions", object{"schema": object{}}))
	check("empty-profile", false, action("exact_actions", object{"executionProfileId": ""}))
	check("wildcard-profile", false, action("exact_actions", object{"executionProfileId": "*"}))
	check("missing-schema", false, action("argument_schema", nil))
	check("missing-repository", false, action("github_repository", object{"owner": "owner"}))
	check("missing-entities", false, action("home_assistant_entity_control", nil))
	check("empty-inbox", false, inbox(object{}))
	check("all-false", false, inbox(object{"allSandboxes": false}))
	check("empty-tags", false, inbox(object{"inboxTags": []any{}}))
	check("empty-tag", false, inbox(object{"inboxTags": []any{""}}))
	check("unpinned-inbox", false, inbox(object{"sandboxes": []any{object{"name": "coordinator"}}}))
	check("malformed-uid", false, inbox(object{"sandboxes": []any{object{"name": "dev-1", "uid": "dev-1"}}}))
	withHosts := inbox(all)
	withHosts["hosts"] = hosts
	check("inbox-hosts", false, withHosts)
	check("invalid-inbox-operation", false, object{"type": "session_inbox_access", "targets": all, "operations": []any{"read_transcript"}})
	check("missing-inbox-operations", false, object{"type": "session_inbox_access", "targets": all})
	check("egress-operations", false, object{"type": "egress", "hosts": hosts, "operations": []any{"send_message"}})
	withTargets := action("exact_actions", nil)
	withTargets["targets"] = all
	check("action-targets", false, withTargets)
	check("missing-environments", false, object{"type": "environment", "operations": resume})
	check("missing-operations", false, object{"type": "environment", "environments": []any{unpinned}})
	check("unpinned-sandbox", false, environment(resume, unpinned))
	check("send", false, environment([]any{"send_message"}, unpinned))
	check("unpinned-bind", false, environment(bind, unpinned))
	check("unpinned-resume-bind", false, environment([]any{"resume", "bind_session"}, unpinned))
	check("delete", false, environment([]any{"delete"}, self))
	check("empty-environment", false, environment(resume, object{}))
	check("empty-sandbox", false, environment(resume, object{"sandbox": object{}}))
	check("empty-identity", false, environment(resume, object{"boundIdentity": object{}}))
	check("self-uid", false, environment(resume, object{"boundIdentity": object{"self": true, "uid": uid}}))
	check("self-name", false, environment(resume, object{"boundIdentity": object{"self": true, "name": "worker"}}))
	withTargets = environment(resume, unpinned)
	withTargets["targets"] = all
	check("environment-targets", false, withTargets)

	egress := object{"type": "egress", "hosts": hosts, "credentialRef": object{"name": "token", "uid": uid}}
	policies := object{"credentials": object{"token": object{"resolve": "Always"}}}
	a.check(t, "resolved-credential", object{"rules": []any{egress}}, policies, true)
}

func checkBindings(t *testing.T, a admission) {
	account := object{"namespace": "test", "name": "test-workload"}
	identity := object{"identity": object{"name": "test-agent"}}
	sets := []any{"basic"}
	for _, tc := range []struct {
		name    string
		valid   bool
		subject object
	}{
		{"service-account", true, account},
		{"identity", true, identity},
		{"all", true, object{"allIdentities": true}},
		{"all-false", false, object{"allIdentities": false}},
		{"all-identity", false, object{"allIdentities": true, "identity": identity["identity"]}},
		{"all-service-account", false, object{"allIdentities": true, "namespace": "test", "name": "test-workload"}},
		{"all-name", false, object{"allIdentities": true, "name": "test-workload"}},
		{"all-namespace", false, object{"allIdentities": true, "namespace": "test"}},
		{"both", false, object{"namespace": "test", "name": "test-workload", "identity": identity["identity"]}},
		{"identity-namespace", false, object{"namespace": "test", "identity": identity["identity"]}},
		{"empty-subject", false, object{}},
		{"missing-name", false, object{"namespace": "test"}},
		{"missing-namespace", false, object{"name": "test-workload"}},
		{"empty-name", false, object{"namespace": "test", "name": ""}},
		{"empty-namespace", false, object{"namespace": "", "name": "test-workload"}},
		{"empty-identity-name", false, object{"identity": object{"name": ""}}},
	} {
		a.check(t, tc.name, object{"subject": tc.subject, "policySets": sets}, nil, tc.valid)
	}
	pin := object{"uid": "11111111-1111-4111-8111-111111111111"}
	a.check(t, "direct-pins", object{"subject": object{"identity": pin}, "policySetRefs": []any{pin}}, nil, true)
	a.check(t, "empty-refs", object{"subject": identity, "policySetRefs": []any{}}, nil, false)
	a.check(t, "missing-subject", object{"policySets": sets}, nil, false)
	a.check(t, "missing-sets", object{"subject": account}, nil, false)
	a.check(t, "empty-sets", object{"subject": account, "policySets": []any{}}, nil, false)
	a.check(t, "empty-set-name", object{"subject": account, "policySets": []any{""}}, nil, false)
	fields := object{"subject": identity, "policySets": sets}
	a.check(t, "identity-resolution", fields, object{
		"identity":   object{"resolve": "IfNotPresent"},
		"policySets": object{"basic": object{"resolve": "Always"}},
	}, true)
	a.check(t, "invalid-reference-policy", fields, object{"policySets": object{"basic": object{"resolve": "Sometimes"}}}, false)
}
