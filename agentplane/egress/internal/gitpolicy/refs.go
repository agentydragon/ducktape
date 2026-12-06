// Package gitpolicy authorizes Git ref operations and GitHub pull request requests.
package gitpolicy

import "strings"

// MatchBranch matches a fully qualified branch against a Git push destination pattern.
func MatchBranch(pattern, ref string) bool {
	if !ValidBranch(ref) || !strings.HasPrefix(pattern, "refs/heads/") {
		return false
	}
	prefix, suffix, wildcard := strings.Cut(pattern, "*")
	if !wildcard {
		return ref == pattern
	}
	return !strings.Contains(suffix, "*") && len(ref) >= len(prefix)+len(suffix) &&
		strings.HasPrefix(ref, prefix) && strings.HasSuffix(ref, suffix)
}

func validPattern(pattern string) bool {
	return strings.Count(pattern, "*") <= 1 && ValidBranch(strings.Replace(pattern, "*", "x", 1))
}

// ValidBranch implements Git's refname constraints for fully qualified branches.
func ValidBranch(ref string) bool {
	name, ok := strings.CutPrefix(ref, "refs/heads/")
	if !ok || name == "" || strings.HasSuffix(name, ".") ||
		strings.Contains(name, "..") || strings.Contains(name, "@{") {
		return false
	}
	for _, c := range []byte(name) {
		if c <= ' ' || c == 127 || strings.ContainsRune("~^:?*[\\", rune(c)) {
			return false
		}
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}
