package identitystore

import (
	"context"
	"database/sql"
	"fmt"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/google/uuid"
	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

var gitSelectors = goose.NewGoMigration(44, &goose.GoFunc{RunTx: migrateGitSelectors}, nil)

func migrateGitSelectors(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT uid, record FROM policy_object WHERE kind = 'PolicySet' FOR UPDATE`)
	if err != nil {
		return err
	}
	defer rows.Close()
	updates := map[uuid.UUID][]byte{}
	for rows.Next() {
		var uid uuid.UUID
		var record []byte
		if err := rows.Scan(&uid, &record); err != nil {
			return err
		}
		var set recordspb.PolicySet
		if err := proto.Unmarshal(record, &set); err != nil {
			return fmt.Errorf("decode PolicySet %s: %w", uid, err)
		}
		changed, err := convertGitSelectors(&set)
		if err != nil {
			return fmt.Errorf("convert PolicySet %s: %w", uid, err)
		}
		if !changed {
			continue
		}
		if updates[uid], err = proto.Marshal(&set); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for uid, record := range updates {
		if _, err := tx.ExecContext(ctx, `UPDATE policy_object SET record = $1 WHERE uid = $2`, record, uid); err != nil {
			return fmt.Errorf("rewrite PolicySet %s: %w", uid, err)
		}
	}
	return nil
}

// Only migration 44 reads the retired length-delimited fields. Reject any
// other unknown field rather than dropping a constraint during the rewrite.
func retiredStrings(m proto.Message, field protowire.Number) ([]string, error) {
	raw := m.ProtoReflect().GetUnknown()
	var values []string
	for len(raw) > 0 {
		number, typ, n := protowire.ConsumeTag(raw)
		if n < 0 || number != field || typ != protowire.BytesType {
			return nil, fmt.Errorf("unexpected field in %T", m)
		}
		value, size := protowire.ConsumeString(raw[n:])
		if size < 0 {
			return nil, protowire.ParseError(size)
		}
		values = append(values, value)
		raw = raw[n+size:]
	}
	m.ProtoReflect().SetUnknown(nil)
	return values, nil
}

func convertGitSelectors(set *recordspb.PolicySet) (bool, error) {
	changed := false
	for _, g := range set.GetSpec().GetGrants() {
		if g.GetGit() == nil && g.GetGithub() == nil {
			continue
		}
		for _, p := range g.GetGit().GetRepository().GetPush() {
			ops, err := retiredStrings(p, 2)
			if err != nil {
				return false, err
			}
			if len(ops) > 0 && len(p.Operations) > 0 {
				return false, fmt.Errorf("mixed Git operations")
			}
			for _, op := range ops {
				var value resourcepb.GitPushRule_Operation
				switch op {
				case "create":
					value = resourcepb.GitPushRule_OPERATION_CREATE
				case "forcePush":
					value = resourcepb.GitPushRule_OPERATION_FORCE_PUSH
				case "delete":
					value = resourcepb.GitPushRule_OPERATION_DELETE
				default:
					return false, fmt.Errorf("invalid Git operation")
				}
				p.Operations = append(p.Operations, value)
				changed = true
			}
		}
		repo := g.GetGithub().GetRepository()
		pr := repo.GetPullRequests()
		for _, auth := range []*resourcepb.GitHubPRAuthor{pr.GetEdit(), pr.GetClose()} {
			if auth != nil {
				if err := convertAuthor(auth, &auth.AuthoredByCredentialPrincipal, &changed); err != nil {
					return false, err
				}
			}
		}
		if member := repo.GetStacks().GetMemberPullRequests(); member != nil {
			if err := convertAuthor(member, &member.AuthoredByCredentialPrincipal, &changed); err != nil {
				return false, err
			}
		}
		if err := grants.Check(g); err != nil {
			return false, err
		}
	}
	return changed, nil
}

func convertAuthor(m proto.Message, author **resourcepb.AuthoredByCredentialPrincipal, changed *bool) error {
	values, err := retiredStrings(m, 1)
	if err != nil {
		return err
	}
	if len(values) == 0 && *author != nil {
		return nil
	}
	if len(values) != 1 || values[0] != "credentialPrincipal" || *author != nil {
		return fmt.Errorf("invalid GitHub author restriction")
	}
	*author = &resourcepb.AuthoredByCredentialPrincipal{}
	*changed = true
	return nil
}
