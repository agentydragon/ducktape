package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	bespb "github.com/buildbuddy-io/buildbuddy/proto/build_event_stream"
	"github.com/spf13/cobra"
)

// Artifacts and tool logs both carry a BES File. Keep the invocation that
// published it, which may be a child of the one named on the command line.
type buildOutput interface {
	GetFile() *bespb.File
	GetInvocationId() string
	matchKey() string
	downloadName(base string, repeated bool) string
}

// The two commands resolve a single match differently (including diagnostics),
// but --all, output paths and optional patterns have the same semantics.
func downloadCmd[T buildOutput](
	kind, help string,
	list func(*client, string) ([]T, error),
	filter func([]T, string) []T,
	resolve func([]T, string) (T, error),
) *cobra.Command {
	var output string
	var all bool
	cmd := &cobra.Command{
		Use:   "download <invocation-id> [name-pattern]",
		Short: "Download matching " + kind,
		Long:  help,
		Args:  cobra.RangeArgs(1, 2),
		RunE: withClient(func(c *client, args []string) error {
			items, err := list(c, args[0])
			if err != nil {
				return err
			}
			if all {
				if len(args) == 2 {
					items = filter(items, args[1])
					if len(items) == 0 {
						return fmt.Errorf("no %s matching %q", kind, args[1])
					}
				}
				if len(items) == 0 {
					return fmt.Errorf("no %s found", kind)
				}
				return downloadAll(c, items, output)
			}
			if len(args) < 2 {
				return fmt.Errorf("requires a name-pattern (or use --all with no pattern)")
			}
			match, err := resolve(items, args[1])
			if err != nil {
				return err
			}
			return saveOutput(c, match, output)
		}),
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "output directory for --all, or file path for single download")
	cmd.Flags().BoolVar(&all, "all", false, "download all matching "+kind+" (default: first match only)")
	return cmd
}

func readOutput(c *client, item buildOutput) ([]byte, error) {
	file := item.GetFile()
	if uri := file.GetUri(); uri != "" {
		return c.fetchURL(c.bytestreamDownloadURL(item.GetInvocationId(), uri))
	}
	if contents, ok := file.GetFile().(*bespb.File_Contents); ok {
		return contents.Contents, nil
	}
	return nil, fmt.Errorf("%q has neither a URI nor inline contents", item.matchKey())
}

func printOutput(c *client, item buildOutput) error {
	data, err := readOutput(c, item)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(data)
	return err
}

func saveOutput(c *client, item buildOutput, dest string) error {
	if dest == "" {
		dest = filepath.Base(item.GetFile().GetName())
	}
	data, err := readOutput(c, item)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dest, data, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Downloaded to %s (%d bytes)\n", dest, len(data))
	return nil
}

func downloadAll[T buildOutput](c *client, items []T, dir string) error {
	if dir == "" {
		dir = "."
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	names := downloadNames(items)
	var failures []error
	for i, item := range items {
		if err := saveOutput(c, item, filepath.Join(dir, names[i])); err != nil {
			failures = append(failures, fmt.Errorf("download %s: %w", item.matchKey(), err))
		}
	}
	return errors.Join(failures...)
}

// Even qualified names can collide, e.g. logs from different paths or
// outputs of one target under different build configurations.
func downloadNames[T buildOutput](items []T) []string {
	counts := map[string]int{}
	for _, item := range items {
		counts[filepath.Base(item.GetFile().GetName())]++
	}
	names := make([]string, len(items))
	used := map[string]bool{}
	for i, item := range items {
		base := filepath.Base(item.GetFile().GetName())
		name := item.downloadName(base, counts[base] > 1)
		unique := name
		for n := 2; used[unique]; n++ {
			unique = fmt.Sprintf("%s.%d", name, n)
		}
		used[unique] = true
		names[i] = unique
	}
	return names
}
