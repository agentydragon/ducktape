// Package envpolicy translates Executor policies to Codex and builds native child environments.
package envpolicy

import (
	"errors"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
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

func contains(names []string, key string) bool {
	return slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(name, key) })
}

// Build applies the Codex shell policy. A nil policy inherits nothing.
func (p *Policy) Build(explicit map[string]string, rules *envconfig.NativeEnvironmentPolicy) ([]string, error) {
	// CLEANUP(added 2027-01-01): delete once all Runtime writers supply environment_policy.
	if rules == nil {
		rules = &envconfig.NativeEnvironmentPolicy{
			Core: &envconfig.NativeEnvironmentPolicy_Names{Names: []string{
				"PATH", "SHELL", "TMPDIR", "TEMP", "TMP", "HOME", "LANG", "LC_ALL", "LC_CTYPE", "LOGNAME", "USER",
			}},
			Restricted: &envconfig.NativeEnvironmentPolicy_Names{Names: []string{
				"CODEX_EXEC_SERVER_NOISE_AUTH_TOKEN", "NODE_REPL_AUTH_TOKEN", "CODEX_GUARDIAN_DECISIONS_API_KEY",
				"OPENAI_FEDERATION_RULE_ID", "OPENAI_IDENTITY_TOKEN_FILE", "OPENAI_WORKLOAD_IDENTITY_CONTEXT",
			}},
		}
	}
	env := map[string]string{}
	if p != nil {
		// Codex disables its *KEY*, *SECRET* and *TOKEN* filters by default.
		// Reject requests for those filters before inheriting any variables.
		if !p.IgnoreDefaultExcludes {
			return nil, errors.New("native execution requires ignore_default_excludes (ignoreDefaultExcludes) to be true")
		}
		switch p.Inherit {
		case "none":
		case "core", "all":
			for _, entry := range os.Environ() {
				k, v, ok := strings.Cut(entry, "=")
				if !ok || (p.Inherit == "core" && !contains(rules.GetCore().GetNames(), k)) {
					continue
				}
				env[k] = v
			}
		default:
			return nil, errors.New("unsupported inherit policy")
		}
		if _, err := takeMatches(env, p.Exclude); err != nil {
			return nil, err
		}
		maps.Copy(env, p.Set)
		if len(p.IncludeOnly) > 0 {
			selected, err := takeMatches(env, p.IncludeOnly)
			if err != nil {
				return nil, err
			}
			env = selected
		}
	}
	// Explicit values override the optional filters. No source can grant a restricted key.
	maps.Copy(env, explicit)
	result := make([]string, 0, len(env))
	for _, k := range slices.Sorted(maps.Keys(env)) {
		if !contains(rules.GetRestricted().GetNames(), k) {
			result = append(result, k+"="+env[k])
		}
	}
	return result, nil
}

// takeMatches moves matching entries out of env. Only * and ? are wildcards.
// Compile one expression at a time, once per pattern rather than once per key.
func takeMatches(env map[string]string, patterns []string) (map[string]string, error) {
	selected := map[string]string{}
	for _, pattern := range patterns {
		if len(env) == 0 {
			break
		}
		var expr strings.Builder
		expr.WriteString("(?i)^")
		for _, r := range pattern {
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
		re, err := regexp.Compile(expr.String())
		if err != nil {
			return nil, errors.New("invalid environment pattern")
		}
		for k, v := range env {
			if re.MatchString(k) {
				selected[k] = v
				delete(env, k)
			}
		}
	}
	return selected, nil
}
