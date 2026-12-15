package environments

import (
	"context"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	pb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/spf13/cobra"
)

func (a *commands) showVolume(v *pb.Volume) error {
	if a.JSON() {
		return a.writeProtoJSON(v)
	}
	r := v.GetRequest()
	_, err := fmt.Fprintf(a.Stdout(), "%s %s %s class=%s bytes=%d state=%s deleting=%t claim=%s/%s claim_uid=%s environment=%s environment_uid=%s\n", r.GetUid(), r.GetPurpose(), r.GetLayout(), r.GetStorageClass(), r.GetCapacityBytes(), v.GetBackingState(), v.GetDeleting(), v.GetNamespace(), v.GetClaimName(), v.GetClaimUid(), v.GetEnvironmentName(), v.GetEnvironmentUid())
	return err
}

func (a *commands) volumesCommand() *cobra.Command {
	var after string
	list := &cobra.Command{Use: "list", Short: "List one page of retained Volumes", Args: cobra.NoArgs, RunE: a.environmentCommand(func(ctx context.Context, client pb.EnvironmentServiceClient, _ []string) error {
		page, err := client.ListVolumes(ctx, &pb.ListVolumesRequest{AfterUid: after})
		if err != nil {
			return invocation.GRPCFailure(ctx, err)
		}
		if a.JSON() {
			return a.writeProtoJSON(page)
		}
		for _, v := range page.Volumes {
			if err := a.showVolume(v); err != nil {
				return err
			}
		}
		if page.NextAfterUid != "" {
			_, err = fmt.Fprintln(a.Stdout(), "next_after_uid="+page.NextAfterUid)
		}
		return err
	})}
	list.Flags().StringVar(&after, "after", "", "continue after this Volume UUID")
	get := &cobra.Command{Use: "get UID", Short: "Inspect one Volume and its attachment", Args: cobra.ExactArgs(1), RunE: a.environmentCommand(func(ctx context.Context, client pb.EnvironmentServiceClient, args []string) error {
		v, err := client.GetVolume(ctx, &pb.GetVolumeRequest{Uid: args[0]})
		if err != nil {
			return invocation.GRPCFailure(ctx, err)
		}
		return a.showVolume(v)
	})}
	var r pb.CreateVolumeRequest
	create := &cobra.Command{Use: "create UID", Short: "Create a retained Volume; retry with the same UUID and flags", Args: cobra.ExactArgs(1), RunE: a.environmentCommand(func(ctx context.Context, client pb.EnvironmentServiceClient, args []string) error {
		r.Uid = args[0]
		v, err := client.CreateVolume(ctx, &r)
		if err != nil {
			return invocation.GRPCFailure(ctx, err)
		}
		return a.showVolume(v)
	})}
	create.Flags().StringVar(&r.Purpose, "purpose", "", "Workspace or HarnessStore")
	create.Flags().StringVar(&r.Layout, "layout", "DirectoryTree", "DirectoryTree, RawDiskImage or BlockFilesystem")
	create.Flags().StringVar(&r.StorageClass, "storage-class", "", "Kubernetes storage class")
	create.Flags().Int64Var(&r.CapacityBytes, "bytes", 0, "requested capacity in bytes")
	for _, flag := range []string{"purpose", "storage-class", "bytes"} {
		_ = create.MarkFlagRequired(flag)
	}
	return invocation.Group("volumes", "Manage independent Volumes (manager only)", "Requires an EnvironmentService manager connection.", list, get, create)
}

func (a *commands) createEnvironmentCommand() *cobra.Command {
	var r pb.CreateEnvironmentRequest
	cmd := &cobra.Command{Use: "create NAME", Short: "Create an Environment for an existing Identity (manager only)", Args: cobra.ExactArgs(1), RunE: a.environmentCommand(func(ctx context.Context, client pb.EnvironmentServiceClient, args []string) error {
		r.Name = args[0]
		target, err := client.CreateEnvironment(ctx, &r)
		if err != nil {
			return invocation.GRPCFailure(ctx, err)
		}
		if a.JSON() {
			return a.writeProtoJSON(target)
		}
		_, err = fmt.Fprintf(a.Stdout(), "%s/%s uid=%s\n", target.Namespace, target.Name, target.Uid)
		return err
	})}
	cmd.Flags().StringVar(&r.Template, "template", "", "runtime template")
	cmd.Flags().StringVar(&r.Bootstrap, "bootstrap", "", "bootstrap script; reuse the exact original script with a retained harness store")
	cmd.Flags().StringVar(&r.ActingIdentityUid, "identity-uid", "", "exact acting Identity UID")
	cmd.Flags().StringVar(&r.HarnessStoreUid, "harness-store-uid", "", "attach an independent HarnessStore")
	cmd.Flags().StringVar(&r.WorkspaceVolumeUid, "workspace-volume-uid", "", "attach an independent Workspace")
	_ = cmd.MarkFlagRequired("template")
	_ = cmd.MarkFlagRequired("identity-uid")
	return cmd
}
