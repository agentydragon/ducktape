package identitystore

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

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
	return rewritePolicySets(ctx, tx, convertGitSelectors)
}

func rewritePolicySets(ctx context.Context, tx *sql.Tx, convert func(*recordspb.PolicySet) (bool, error)) error {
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
		changed, err := convert(&set)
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
func retiredFields(raw []byte, fields ...protowire.Number) (map[protowire.Number][]string, error) {
	values := map[protowire.Number][]string{}
	for len(raw) > 0 {
		number, typ, n := protowire.ConsumeTag(raw)
		if n < 0 || !slices.Contains(fields, number) || typ != protowire.BytesType {
			return nil, fmt.Errorf("unexpected Git selector field %d", number)
		}
		value, size := protowire.ConsumeString(raw[n:])
		if size < 0 {
			return nil, protowire.ParseError(size)
		}
		values[number] = append(values[number], value)
		raw = raw[n+size:]
	}
	return values, nil
}

func convertGitSelectors(set *recordspb.PolicySet) (bool, error) {
	changed := false
	for _, g := range set.GetSpec().GetGrants() {
		if g.GetGit() == nil && g.GetGithub() == nil {
			continue
		}
		for _, p := range g.GetGit().GetRepository().GetPush() {
			fields, err := retiredFields(p.ProtoReflect().GetUnknown(), 2)
			ops := fields[2]
			p.ProtoReflect().SetUnknown(nil)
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
		if pr := repo.GetPullRequests(); pr != nil && len(pr.ProtoReflect().GetUnknown()) != 0 {
			fields, err := retiredFields(pr.ProtoReflect().GetUnknown(), 3, 4)
			if err != nil {
				return false, err
			}
			for number, values := range fields {
				if len(values) != 1 || values[0] != "\x0a\x13credentialPrincipal" {
					return false, fmt.Errorf("invalid PR author constraint")
				}
				if number == 3 {
					pr.EditOwn = true
				} else {
					pr.CloseOwn = true
				}
			}
			pr.ProtoReflect().SetUnknown(nil)
			changed = true
		}
		if stacks := repo.GetStacks(); stacks != nil && len(stacks.ProtoReflect().GetUnknown()) != 0 {
			fields, err := retiredFields(stacks.ProtoReflect().GetUnknown(), 5)
			if err != nil || len(fields[5]) != 1 || len(stacks.MemberHeadRefs) != 0 {
				return false, fmt.Errorf("invalid stack member selector")
			}
			member, err := retiredFields([]byte(fields[5][0]), 1, 2)
			if err != nil || len(member[1]) != 1 || member[1][0] != "credentialPrincipal" || len(member[2]) == 0 {
				return false, fmt.Errorf("invalid stack member constraints")
			}
			stacks.MemberHeadRefs = member[2]
			stacks.ProtoReflect().SetUnknown(nil)
			changed = true
		}
		// Records crossing both migrations may still have the retired credential name.
		checked := proto.CloneOf(g)
		if ref := grants.Credential(checked); ref != nil {
			if _, err := retiredFields(ref.ProtoReflect().GetUnknown(), 1); err != nil {
				return false, err
			}
			ref.ProtoReflect().SetUnknown(nil)
		}
		if err := grants.Check(checked); err != nil {
			return false, err
		}
	}
	return changed, nil
}
