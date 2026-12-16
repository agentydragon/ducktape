// Package journalmaintenance parses the scope for guarded Sampler journal
// reclamation.
package journalmaintenance

import (
	"errors"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
)

const (
	MinRecentTail uint64 = 4096
	MaxRecentTail uint64 = 2147483647
	maxSequence   uint64 = 9223372036854775807
)

// Scope identifies either Sessions to inspect or journal intervals to reclaim.
type Scope struct {
	All      bool
	Sessions []string
	Ranges   []Range
}

// Range selects journal sequence numbers strictly after After through Through.
type Range struct {
	SessionID      string
	After, Through uint64
}

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(value string) error {
	*s = append(*s, value)
	return nil
}

type rangeList []Range

func (r *rangeList) String() string { return "" }

func (r *rangeList) Set(value string) error {
	parsed, err := ParseRange(value)
	if err != nil {
		return err
	}
	*r = append(*r, parsed)
	return nil
}

// Flags adds the journal scope flags to fs. Range syntax is
// canonical-uuid:after:through.
func (s *Scope) Flags(fs *flag.FlagSet) {
	fs.BoolVar(&s.All, "all", false, "scan every Session (dry-run only)")
	fs.Var((*stringList)(&s.Sessions), "session", "Session UUID to preview; may be repeated")
	fs.Var((*rangeList)(&s.Ranges), "range", "journal interval canonical-uuid:after:through; may be repeated for apply")
}

// ParseRange parses one strictly decimal, nonempty interval.
func ParseRange(value string) (Range, error) {
	parts := strings.Split(value, ":")
	if len(parts) != 3 || !canonicaluuid.Valid(parts[0]) {
		return Range{}, errors.New("expected --range canonical-uuid:after:through")
	}
	after, err := parseSequence(parts[1])
	if err != nil {
		return Range{}, fmt.Errorf("invalid --range after value: %w", err)
	}
	through, err := parseSequence(parts[2])
	if err != nil {
		return Range{}, fmt.Errorf("invalid --range through value: %w", err)
	}
	if after >= through {
		return Range{}, errors.New("--range requires after < through")
	}
	return Range{SessionID: parts[0], After: after, Through: through}, nil
}

func parseSequence(value string) (uint64, error) {
	if value == "" {
		return 0, errors.New("expected decimal sequence")
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return 0, errors.New("expected decimal sequence")
		}
	}
	n, err := strconv.ParseUint(value, 10, 63)
	if err != nil || n > maxSequence {
		return 0, errors.New("sequence is outside the signed 64-bit range")
	}
	return n, nil
}

// Validate enforces the separate inspection and reclamation scope contracts.
func (s Scope) Validate(apply bool, recentTail uint64) error {
	if recentTail < MinRecentTail || recentTail > MaxRecentTail {
		return fmt.Errorf("--recent-tail must be between %d and %d", MinRecentTail, MaxRecentTail)
	}
	if apply {
		if s.All || len(s.Sessions) != 0 || len(s.Ranges) == 0 {
			return errors.New("--apply requires one or more --range values and forbids --all and --session")
		}
	} else if len(s.Ranges) != 0 || s.All == (len(s.Sessions) != 0) {
		return errors.New("dry-run requires either --all or one or more --session values and forbids --range")
	}

	seen := make(map[string]struct{}, len(s.Sessions)+len(s.Ranges))
	for _, session := range s.Sessions {
		if !canonicaluuid.Valid(session) {
			return errors.New("expected a canonical nonzero Session UUID")
		}
		if _, ok := seen[session]; ok {
			return errors.New("duplicate Session UUID")
		}
		seen[session] = struct{}{}
	}
	for _, r := range s.Ranges {
		if !canonicaluuid.Valid(r.SessionID) || r.After >= r.Through || r.Through > maxSequence {
			return errors.New("invalid journal range")
		}
		if _, ok := seen[r.SessionID]; ok {
			return errors.New("duplicate Session UUID")
		}
		seen[r.SessionID] = struct{}{}
	}
	return nil
}
