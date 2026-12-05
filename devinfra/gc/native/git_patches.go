package main

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
)

type gitProofCache struct {
	patchMu sync.Mutex
	patches map[string]*patchBatch
	paths   sync.Map // commit ID to changed paths

	loadMergeInputs sync.Once
	mainTree        string
	alternates      string
}

type patchBatch struct {
	done chan struct{}
	ids  map[string]string
	err  error
}

func (r gitRepository) patchIDs(ctx context.Context, commits []string) (map[string]string, error) {
	cache := r.proofs
	cache.patchMu.Lock()
	batches := make([]*patchBatch, len(commits))
	var missing []string
	for i, commit := range commits {
		batches[i] = cache.patches[commit]
		if batches[i] == nil {
			missing = append(missing, commit)
		}
	}

	// Claim missing commits before running Git so concurrent proofs share
	// overlapping ranges. Publish all owned batches before waiting on peers.
	type job struct {
		commits []string
		batch   *patchBatch
	}
	var owned []job
	for chunk := range slices.Chunk(missing, 1024) {
		batch := &patchBatch{done: make(chan struct{})}
		owned = append(owned, job{chunk, batch})
		for _, commit := range chunk {
			cache.patches[commit] = batch
		}
	}
	for i, batch := range batches {
		if batch == nil {
			batches[i] = cache.patches[commits[i]]
		}
	}
	cache.patchMu.Unlock()

	for _, job := range owned {
		job.batch.err = ctx.Err()
		if job.batch.err == nil {
			job.batch.ids, job.batch.err = r.computePatchIDs(ctx, job.commits)
		}
		close(job.batch.done)
	}
	ids := make(map[string]string, len(commits))
	for i, commit := range commits {
		batch := batches[i]
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-batch.done:
			if batch.err != nil {
				return nil, batch.err
			}
			if id := batch.ids[commit]; id != "" {
				ids[commit] = id
			}
		}
	}
	return ids, nil
}

func (r gitRepository) patchPaths(ctx context.Context, commit string) (string, error) {
	if paths, ok := r.proofs.paths.Load(commit); ok {
		return paths.(string), nil
	}
	// Patch IDs can omit a path header between consecutive binary diffs.
	paths, err := r.read(ctx, "-c", "core.quotePath=true", "diff-tree", "--root", "--no-commit-id",
		"--name-only", "--no-renames", "--ignore-submodules=none", "-r", commit)
	if err == nil {
		r.proofs.paths.Store(commit, paths)
	}
	return paths, err
}

func (r gitRepository) computePatchIDs(ctx context.Context, commits []string) (map[string]string, error) {
	diff := gitCommand(ctx, r.path, "log", "--format=%H", "--no-merges", "--no-show-signature", "--no-notes",
		"--no-color", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-relative", "--full-index",
		"--submodule=short", "--ignore-submodules=none", "--unified=3", "--no-walk=unsorted", "--stdin", "--")
	diff.Stdin = strings.NewReader(strings.Join(commits, "\n") + "\n")
	patchID := gitCommand(ctx, r.path, "patch-id", "--verbatim")
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	defer writer.Close()
	diff.Stdout = writer
	patchID.Stdin = reader
	if err := diff.Start(); err != nil {
		return nil, err
	}
	writer.Close()
	output, patchErr := gitOutput(patchID)
	reader.Close()
	if err := errors.Join(patchErr, diff.Wait()); err != nil {
		return nil, err
	}
	ids := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSuffix(output, "\n"), "\n") {
		if id, commit, ok := strings.Cut(line, " "); ok {
			ids[commit] = id
		}
	}
	return ids, nil
}
