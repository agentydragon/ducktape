package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func (r gitRepository) sameTreeAfterMerge(ctx context.Context, tip string) bool {
	r.proofs.loadMergeInputs.Do(func() {
		mainTree, err := r.read(ctx, "rev-parse", "--verify", r.mainTip+"^{tree}")
		if err != nil {
			return
		}
		objects, err := r.read(ctx, "rev-parse", "--path-format=absolute", "--git-path", "objects")
		if err == nil {
			r.proofs.mainTree = strings.TrimSpace(mainTree)
			r.proofs.alternates = strconv.Quote(strings.TrimSuffix(objects, "\n"))
		}
	})
	if r.proofs.mainTree == "" || ctx.Err() != nil {
		return false
	}
	if batch := r.mergeBatch; batch != nil && !batch.failed {
		same, err := batch.sameTree(ctx, r, tip)
		if err == nil {
			return same
		}
		batch.close()
		batch.failed = true
	}
	// A fatal per-tip error can abort an entire Git batch. Fall back to
	// isolated commands and keep accepting valid proofs for other tips.
	cmd, scratch, err := r.mergeTreeCommand(ctx, r.mainTip, tip)
	if err != nil {
		return false
	}
	defer os.RemoveAll(scratch)
	out, err := gitOutput(cmd)
	return err == nil && strings.TrimSpace(out) == r.proofs.mainTree
}

func (r gitRepository) mergeTreeCommand(ctx context.Context, args ...string) (*exec.Cmd, string, error) {
	// merge-tree writes its results to a disposable object database.
	scratch, err := os.MkdirTemp("", "workspace-gc-git-")
	if err != nil {
		return nil, "", err
	}
	gitArgs := append([]string{"merge-tree", "--write-tree", "--no-messages"}, args...)
	cmd := gitCommand(ctx, r.path, gitArgs...)
	cmd.Env = append(cmd.Env, "GIT_OBJECT_DIRECTORY="+scratch, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+r.proofs.alternates)
	return cmd, scratch, nil
}

// One batch is owned by each proof worker. A slow merge can occupy its worker
// without delaying an independent worktree or branch proof.
type mergeProofBatch struct {
	cmd      *exec.Cmd
	input    io.WriteCloser
	output   *bufio.Reader
	readPipe io.ReadCloser
	stopRead func() bool
	scratch  string
	left     int
	failed   bool
}

func (b *mergeProofBatch) start(ctx context.Context, repo gitRepository) error {
	cmd, scratch, err := repo.mergeTreeCommand(ctx, "--stdin", "--name-only")
	if err != nil {
		return err
	}
	input, err := cmd.StdinPipe()
	if err != nil {
		_ = os.RemoveAll(scratch)
		return err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		_ = input.Close()
		_ = os.RemoveAll(scratch)
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = input.Close()
		_ = output.Close()
		_ = os.RemoveAll(scratch)
		return err
	}
	b.cmd, b.input, b.readPipe, b.output, b.scratch = cmd, input, output, bufio.NewReader(output), scratch
	b.stopRead = context.AfterFunc(ctx, func() { _ = output.Close() })
	// Renew the scratch database periodically to bound stored merge objects.
	b.left = 32
	return nil
}

func (b *mergeProofBatch) close() {
	if b.cmd == nil {
		return
	}
	b.stopRead()
	_ = b.input.Close()
	_ = b.readPipe.Close()
	_ = b.cmd.Wait()
	_ = os.RemoveAll(b.scratch)
	b.cmd = nil
}

func (b *mergeProofBatch) sameTree(ctx context.Context, repo gitRepository, tip string) (bool, error) {
	if b.left == 0 {
		b.close()
		if err := b.start(ctx, repo); err != nil {
			return false, err
		}
	}
	b.left--
	if _, err := fmt.Fprintln(b.input, repo.mainTip, tip); err != nil {
		return false, err
	}
	status, err := b.output.ReadString(0)
	if err != nil {
		return false, err
	}
	if status != "0\x00" && status != "1\x00" {
		return false, errors.New("invalid merge-tree status")
	}
	tree, err := b.output.ReadString(0)
	if err != nil {
		return false, err
	}
	// With --no-messages the record ends after the conflicted paths, with
	// an empty field. Each filename is NUL-terminated even if it has newlines.
	for {
		path, err := b.output.ReadString(0)
		if err != nil {
			return false, err
		}
		if path == "\x00" {
			return status == "1\x00" && tree == repo.proofs.mainTree+"\x00", nil
		}
		if status == "1\x00" {
			return false, errors.New("unexpected conflict paths for a clean merge")
		}
	}
}
