package eventblock

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestCut(t *testing.T) {
	p, err := NewPacker(Profile{TargetBytes: 16, TargetEntries: 3, Level: 3})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		sizes []int
		flush bool
		want  Cut
	}{
		{"equality", []int{12}, false, Cut{Seal, 1}},
		{"crossing", []int{6, 10}, false, Cut{Seal, 2}},
		{"large singleton", []int{128}, false, Cut{Seal, 1}},
		{"count", []int{1, 1, 1}, false, Cut{Seal, 3}},
		{"carry tail", []int{2}, false, Cut{NeedMore, 0}},
		{"flush tail", []int{2}, true, Cut{Seal, 1}},
		{"format barrier", []int{1, MaxBytes}, true, Cut{Seal, 1}},
		{"unrepresentable", []int{MaxBytes}, false, Cut{Standalone, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var f [][]byte
			for _, n := range tc.sizes {
				f = append(f, make([]byte, n))
			}
			if got := p.Next(f, tc.flush); got != tc.want {
				t.Fatalf("cut=%v want=%v", got, tc.want)
			}
		})
	}
}

func TestWire(t *testing.T) {
	p, err := NewPacker(Profile{TargetBytes: 1024, TargetEntries: 2, Level: 3})
	if err != nil {
		t.Fatal(err)
	}
	for _, frames := range [][][]byte{{[]byte("first"), nil, []byte{0xff, 0, 0x80}}, {make([]byte, MaxBytes-4)}} {
		b, err := p.Encode(frames)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Decode(b)
		if err != nil || len(got) != len(frames) {
			t.Fatalf("decode: %v", err)
		}
		for i, f := range got {
			if !bytes.Equal(f, frames[i]) {
				t.Fatal("frame changed")
			}
		}
		if _, err := Decode(b[:len(b)-1]); err == nil {
			t.Fatal("accepted truncation")
		}
		binary.BigEndian.PutUint32(b[len(magic):], 4)
		if _, err := Decode(b); err == nil {
			t.Fatal("accepted inconsistent decoded size")
		}
	}
}

func TestIndependentBlockLimits(t *testing.T) {
	profile := DefaultProfile(32)
	profile.WriteLimits = Limits{MaxEntries: 2, MaxBytes: 12}
	p, err := NewPacker(profile)
	if err != nil {
		t.Fatal(err)
	}
	frames := [][]byte{[]byte("ab"), []byte("cd")}
	b, err := p.Encode(frames)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := profile.WriteLimits.Decode(b); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		sizes []int
		cut   Cut
	}{
		{[]int{1, 1, 1}, Cut{Seal, 2}},
		{[]int{3, 2}, Cut{Seal, 1}},
		{[]int{9}, Cut{Standalone, 1}},
	} {
		if got := p.NextSizes(tc.sizes, false); got != tc.cut {
			t.Errorf("sizes %v: got %v, want %v", tc.sizes, got, tc.cut)
		}
	}
	old, err := NewPacker(DefaultProfile(32))
	if err != nil {
		t.Fatal(err)
	}
	for _, large := range [][][]byte{{nil, nil, nil}, {make([]byte, 9)}} {
		if _, err := p.Encode(large); err == nil {
			t.Fatal("encoded above write limit")
		}
		wire, err := old.Encode(large)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := profile.ReadLimits.Decode(wire); err != nil {
			t.Fatal(err)
		}
		if _, err := profile.WriteLimits.Decode(wire); err == nil {
			t.Fatal("accepted above read limit")
		}
	}
	for _, limits := range []Limits{{MaxEntries: 1}, {MaxBytes: 11}, {MaxEntries: MaxEntries + 1}, {MaxBytes: MaxBytes + 1}} {
		profile.ReadLimits = limits
		if _, err := NewPacker(profile); err == nil {
			t.Fatalf("accepted incompatible read limits %+v", limits)
		}
	}
}
