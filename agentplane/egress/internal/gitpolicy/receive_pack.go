package gitpolicy

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	maxCommandBytes = 256 << 10
	maxPacketBytes  = 65520
)

// PushPermission grants operations on a Git destination pattern.
type PushPermission struct {
	Refs        string `mapstructure:"refs"`
	Create      bool   `mapstructure:"create"`
	FastForward bool   `mapstructure:"fast_forward"`
	ForcePush   bool   `mapstructure:"force_push"` // Allows any update to an existing branch, but not deletion.
}

// ConfirmFastForward verifies that an update cannot be applied as a non-fast-forward.
// The caller must either verify ancestry for this pair of object IDs or ensure the
// trusted upstream rejects non-fast-forwards at the time of the update.
type ConfirmFastForward func(ctx context.Context, ref, oldID, newID string) error

// AuthorizeReceivePack reads a bounded command section before allowing any bytes to
// reach the upstream. On success the returned reader replays it and streams the pack
// from body. The caller owns body, and must reject content encodings it does not decode.
func AuthorizeReceivePack(ctx context.Context, body io.Reader, permissions []PushPermission, confirm ConfirmFastForward) (io.Reader, error) {
	var prefix bytes.Buffer
	commands := map[string]struct{}{}
	type update struct{ ref, oldID, newID string }
	var updates []update
	var oidSize int
	for {
		var header [4]byte
		if _, err := io.ReadFull(body, header[:]); err != nil {
			return nil, fmt.Errorf("read command packet header: %w", err)
		}
		var decoded [2]byte
		if _, err := hex.Decode(decoded[:], header[:]); err != nil {
			return nil, errors.New("invalid command packet header")
		}
		size := int(decoded[0])<<8 | int(decoded[1])
		if max(size, len(header))+prefix.Len() > maxCommandBytes {
			return nil, errors.New("command section too large")
		}
		prefix.Write(header[:])
		if size == 0 {
			break
		}
		if size <= len(header) || size > maxPacketBytes {
			return nil, errors.New("invalid command packet size")
		}
		packet := make([]byte, size-len(header))
		if _, err := io.ReadFull(body, packet); err != nil {
			return nil, fmt.Errorf("read command packet: %w", err)
		}
		prefix.Write(packet)
		line := strings.TrimSuffix(string(packet), "\n")
		if command, capabilities, found := strings.Cut(line, "\x00"); found {
			if len(commands) != 0 || !supportedCapabilities(capabilities) {
				return nil, errors.New("unsupported receive-pack capabilities")
			}
			line = command
		}
		oldID, rest, ok := strings.Cut(line, " ")
		newID, ref, hasRef := strings.Cut(rest, " ")
		if !ok || !hasRef || !ValidBranch(ref) || !validOID(oldID) ||
			len(newID) != len(oldID) || !validOID(newID) ||
			(oidSize != 0 && oidSize != len(oldID)) {
			return nil, errors.New("unsupported receive-pack command")
		}
		oidSize = len(oldID)
		if _, seen := commands[ref]; seen {
			return nil, errors.New("duplicate ref in receive-pack")
		}
		commands[ref] = struct{}{}
		if zeroOID(newID) {
			return nil, errors.New("ref deletion is not allowed")
		}
		create := zeroOID(oldID)
		allowed, unrestricted := false, false
		for _, permission := range permissions {
			if !MatchBranch(permission.Refs, ref) {
				continue
			}
			if create {
				allowed = allowed || permission.Create
			} else {
				allowed = allowed || permission.FastForward || permission.ForcePush
				unrestricted = unrestricted || permission.ForcePush
			}
		}
		if !allowed {
			return nil, errors.New("ref operation is not allowed")
		}
		if !create && !unrestricted {
			updates = append(updates, update{ref, oldID, newID})
		}
	}
	if len(commands) == 0 {
		return nil, errors.New("receive-pack contains no commands")
	}
	for _, u := range updates {
		if confirm == nil {
			return nil, errors.New("fast-forward verification is not configured")
		}
		if err := confirm(ctx, u.ref, u.oldID, u.newID); err != nil {
			return nil, fmt.Errorf("fast-forward verification failed: %w", err)
		}
	}
	return io.MultiReader(&prefix, body), nil
}

func validOID(oid string) bool {
	return (len(oid) == 40 || len(oid) == 64) && strings.IndexFunc(oid, func(c rune) bool {
		return !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f')
	}) == -1
}

func zeroOID(oid string) bool { return strings.Trim(oid, "0") == "" }

func supportedCapabilities(value string) bool {
	for i := range len(value) {
		if value[i] < ' ' || value[i] > '~' {
			return false
		}
	}
	for capability := range strings.FieldsSeq(value) {
		switch capability {
		case "report-status", "report-status-v2", "side-band-64k", "quiet", "atomic", "ofs-delta", "object-format=sha1", "object-format=sha256":
		default:
			if !strings.HasPrefix(capability, "agent=") {
				return false
			}
		}
	}
	return true
}
