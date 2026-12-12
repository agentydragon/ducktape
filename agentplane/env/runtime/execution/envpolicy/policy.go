// Package envpolicy translates Executor policies to Codex and builds native child environments.
package envpolicy

import (
	"errors"
	"os"
	"regexp"
	"sort"
	"strings"

	executorpb "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/executorpb"
)

// Policy builds a child environment on the executor; `env` is applied over it.
// Codex rust-v0.162.1 exec-server-protocol/src/protocol.rs ExecEnvPolicy.
type Policy struct {
	Inherit               string            `json:"inherit"`
	IgnoreDefaultExcludes bool              `json:"ignoreDefaultExcludes"`
	Exclude               []string          `json:"exclude"`
	Set                   map[string]string `json:"set"`
	IncludeOnly           []string          `json:"includeOnly"`
}

// FromProto preserves an absent policy. Codex requires arrays and an object
// for the collection fields of a present policy, even when empty.
func FromProto(policy *executorpb.ExecutionEnvironmentPolicy) *Policy {
	if policy == nil {
		return nil
	}
	exclude := policy.Exclude
	if exclude == nil {
		exclude = []string{}
	}
	set := policy.Set
	if set == nil {
		set = map[string]string{}
	}
	includeOnly := policy.IncludeOnly
	if includeOnly == nil {
		includeOnly = []string{}
	}
	return &Policy{Inherit: policy.Inherit, IgnoreDefaultExcludes: policy.IgnoreDefaultExcludes, Exclude: exclude, Set: set, IncludeOnly: includeOnly}
}

// Build applies the Codex shell policy, including credential scrubbing.
func (policy *Policy) Build(explicit map[string]string) ([]string, error) {
	env := map[string]string{}
	matches := func(key string, patterns []string) bool {
		for _, p := range patterns {
			var expr strings.Builder
			expr.WriteString("(?i)^")
			for _, r := range p {
				switch r {
				case '*':
					expr.WriteString(".*")
				case '?':
					expr.WriteString(".")
				default:
					expr.WriteString(regexp.QuoteMeta(string(r)))
				}
			}
			expr.WriteString("$")
			if regexp.MustCompile(expr.String()).MatchString(key) {
				return true
			}
		}
		return false
	}
	if policy != nil {
		if policy.Inherit != "all" && policy.Inherit != "none" && policy.Inherit != "core" {
			return nil, errors.New("unsupported inherit policy")
		}
		core := []string{"PATH", "SHELL", "TMPDIR", "TEMP", "TMP", "HOME", "LANG", "LC_ALL", "LC_CTYPE", "LOGNAME", "USER"}
		for _, entry := range os.Environ() {
			k, v, ok := strings.Cut(entry, "=")
			if !ok || policy.Inherit == "none" || (policy.Inherit == "core" && !matches(k, core)) {
				continue
			}
			env[k] = v
		}
		for k := range env {
			if (!policy.IgnoreDefaultExcludes && matches(k, []string{"*KEY*", "*SECRET*", "*TOKEN*"})) || matches(k, policy.Exclude) {
				delete(env, k)
			}
		}
		for k, v := range policy.Set {
			env[k] = v
		}
		if len(policy.IncludeOnly) > 0 {
			for k := range env {
				if !matches(k, policy.IncludeOnly) {
					delete(env, k)
				}
			}
		}
	}
	for k, v := range explicit {
		env[k] = v
	}
	restricted := []string{"CODEX_EXEC_SERVER_NOISE_AUTH_TOKEN", "NODE_REPL_AUTH_TOKEN", "CODEX_GUARDIAN_DECISIONS_API_KEY", "OPENAI_FEDERATION_RULE_ID", "OPENAI_IDENTITY_TOKEN_FILE", "OPENAI_WORKLOAD_IDENTITY_CONTEXT"}
	for k := range env {
		if matches(k, restricted) {
			delete(env, k)
		}
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	result := make([]string, 0, len(keys))
	for _, k := range keys {
		result = append(result, k+"="+env[k])
	}
	return result, nil
}
