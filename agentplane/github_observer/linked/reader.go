// Package linked reads GitHub facts in the caller's pinned MCP session. It never
// uses the Observer installation or caches facts across account boundaries.
package linked

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type (
	Repository struct{ Owner, Name string }
	Label      struct{ Name, Color string }
	File       struct{ Path, Content string }
	Snapshot   struct {
		CommitSHA string
		Files     []File
	}
)

// Call is scoped to one account and validates tool availability and argument schemas.
// A nil result means the fact is unavailable.
type Call func(context.Context, string, map[string]any) *mcp.CallToolResult

type Reader struct {
	Repo Repository
	Call Call
}

var (
	githubLabelColor     = regexp.MustCompile(`^[0-9a-fA-F]{6}$`)
	githubCommitSHA      = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
	githubDownloadedText = regexp.MustCompile(`^successfully downloaded (?:text|empty) file(?: \(SHA: [0-9a-fA-F]{40}\))?$`)
)

func (r Reader) Label(ctx context.Context, name string) *Label {
	result := r.Call(ctx, "get_label", map[string]any{"owner": r.Repo.Owner, "repo": r.Repo.Name, "name": name})
	var label Label
	if !decode(result, &label) || !strings.EqualFold(name, label.Name) || !githubLabelColor.MatchString(label.Color) {
		return nil
	}
	return &Label{Name: name, Color: label.Color}
}

// BranchFiles resolves the branch once, then reads literal text blobs at that
// exact commit. Missing or unverifiable files are omitted, never treated as empty.
func (r Reader) BranchFiles(ctx context.Context, branch string, paths []string) *Snapshot {
	head := r.Call(ctx, "get_commit", map[string]any{"owner": r.Repo.Owner, "repo": r.Repo.Name, "sha": "refs/heads/" + branch, "detail": "none"})
	var commit struct{ SHA string }
	if !decode(head, &commit) || !githubCommitSHA.MatchString(commit.SHA) {
		return nil
	}
	files := make([]*File, len(paths))
	var calls sync.WaitGroup
	for i, path := range paths {
		calls.Go(func() {
			result := r.Call(ctx, "get_file_contents", map[string]any{"owner": r.Repo.Owner, "repo": r.Repo.Name, "sha": commit.SHA, "path": path})
			if result != nil {
				files[i] = githubPushFileBaseline(result, r.Repo.Owner, r.Repo.Name, commit.SHA, path)
			}
		})
	}
	calls.Wait()
	snapshot := &Snapshot{CommitSHA: commit.SHA}
	for _, file := range files {
		if file != nil {
			snapshot.Files = append(snapshot.Files, *file)
		}
	}
	return snapshot
}

func decode(result *mcp.CallToolResult, target any) bool {
	if result == nil {
		return false
	}
	if result.StructuredContent != nil {
		payload, err := json.Marshal(result.StructuredContent)
		return err == nil && json.Unmarshal(payload, target) == nil
	}
	if len(result.Content) != 1 {
		return false
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	return ok && json.Unmarshal([]byte(text.Text), target) == nil
}

func githubPushFileBaseline(result *mcp.CallToolResult, owner, repo, sha, path string) *File {
	if len(result.Content) != 2 {
		return nil
	}
	// The success marker distinguishes literal files from symlink targets, directory
	// listings, similar-path suggestions and download links.
	message, ok := result.Content[0].(*mcp.TextContent)
	if !ok || !githubDownloadedText.MatchString(message.Text) {
		return nil
	}
	embedded, ok := result.Content[1].(*mcp.EmbeddedResource)
	if !ok || embedded.Resource == nil {
		return nil
	}
	resource := embedded.Resource
	uri, err := url.Parse(resource.URI)
	if err != nil || uri.Scheme != "repo" || !strings.EqualFold(uri.Host, owner) || uri.User != nil ||
		uri.RawQuery != "" || uri.Fragment != "" {
		return nil
	}
	repository, file, ok := strings.Cut(strings.TrimPrefix(uri.Path, "/"), "/")
	if !ok || !strings.EqualFold(repository, repo) || file != "sha/"+sha+"/contents/"+path ||
		len(resource.Blob) != 0 || len(resource.Text) > 64*1024 || strings.ContainsRune(resource.Text, 0) {
		return nil
	}
	return &File{Path: path, Content: resource.Text}
}
