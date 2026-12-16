package journalmaintenance

import (
	"flag"
	"math"
	"testing"
)

const session = "12345678-1234-4321-8000-123456789abc"

func TestParseRange(t *testing.T) {
	got, err := ParseRange(session + ":0:9223372036854775807")
	if err != nil {
		t.Fatal(err)
	}
	if got != (Range{SessionID: session, After: 0, Through: math.MaxInt64}) {
		t.Fatalf("ParseRange() = %+v", got)
	}
	for _, value := range []string{
		"", "bad:0:1", "00000000-0000-0000-0000-000000000000:0:1",
		session + ":0", session + ":0:1:2", session + ":-1:2", session + ":+1:2",
		session + ":1.0:2", session + ":1:1", session + ":2:1",
		session + ":0:9223372036854775808", session + ":0:", session + ":0:1x",
	} {
		t.Run(value, func(t *testing.T) {
			if _, err := ParseRange(value); err == nil {
				t.Fatalf("ParseRange(%q) succeeded", value)
			}
		})
	}
}

func TestScopeValidate(t *testing.T) {
	rangeFor := func(id string, after, through uint64) Range {
		return Range{SessionID: id, After: after, Through: through}
	}
	for _, tc := range []struct {
		name       string
		scope      Scope
		apply      bool
		recentTail uint64
		wantErr    bool
	}{
		{"all preview", Scope{All: true}, false, MinRecentTail, false},
		{"session preview", Scope{Sessions: []string{session}}, false, MinRecentTail, false},
		{"multiple preview", Scope{Sessions: []string{session, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"}}, false, MinRecentTail, false},
		{"range apply", Scope{Ranges: []Range{rangeFor(session, 0, math.MaxInt64)}}, true, MinRecentTail, false},
		{"missing preview scope", Scope{}, false, MinRecentTail, true},
		{"all and sessions", Scope{All: true, Sessions: []string{session}}, false, MinRecentTail, true},
		{"range dry-run", Scope{Ranges: []Range{rangeFor(session, 0, 1)}}, false, MinRecentTail, true},
		{"all apply", Scope{All: true, Ranges: []Range{rangeFor(session, 0, 1)}}, true, MinRecentTail, true},
		{"session apply", Scope{Sessions: []string{session}, Ranges: []Range{rangeFor("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", 0, 1)}}, true, MinRecentTail, true},
		{"missing apply range", Scope{}, true, MinRecentTail, true},
		{"duplicate sessions", Scope{Sessions: []string{session, session}}, false, MinRecentTail, true},
		{"duplicate range sessions", Scope{Ranges: []Range{rangeFor(session, 0, 1), rangeFor(session, 1, 2)}}, true, MinRecentTail, true},
		{"bad session", Scope{Sessions: []string{"x"}}, false, MinRecentTail, true},
		{"bad interval", Scope{Ranges: []Range{rangeFor(session, 2, 1)}}, true, MinRecentTail, true},
		{"recent tail low", Scope{All: true}, false, MinRecentTail - 1, true},
		{"recent tail high", Scope{All: true}, false, MaxRecentTail + 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.scope.Validate(tc.apply, tc.recentTail)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %t", err, tc.wantErr)
			}
		})
	}
}

func TestFlags(t *testing.T) {
	var scope Scope
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	scope.Flags(fs)
	if err := fs.Parse([]string{"--session=" + session, "--session=aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"}); err != nil {
		t.Fatal(err)
	}
	if err := scope.Validate(false, MinRecentTail); err != nil {
		t.Fatal(err)
	}

	scope = Scope{}
	fs = flag.NewFlagSet("test", flag.ContinueOnError)
	scope.Flags(fs)
	if err := fs.Parse([]string{"--range=" + session + ":7:11", "--range=aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa:10:20"}); err != nil {
		t.Fatal(err)
	}
	if err := scope.Validate(true, MinRecentTail); err != nil {
		t.Fatal(err)
	}
}
