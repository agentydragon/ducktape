package supervisor_image

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"debug/elf"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bazelbuild/rules_go/go/runfiles"
)

type descriptor struct {
	Digest    string `json:"digest"`
	MediaType string `json:"mediaType"`
}

type elfDependencies struct {
	libraries []string
	versions  []elf.DynamicVersionNeed
}

type imageLibrary struct {
	soname       string
	versions     map[string]bool
	dependencies elfDependencies
}

func TestExecutablesUseImageLibraries(t *testing.T) {
	image, err := runfiles.Rlocation(os.Getenv("SUPERVISOR_ELF_TEST_IMAGE"))
	if err != nil {
		t.Fatal(err)
	}
	libraries := imageLibraries(t, image)
	executables := strings.Fields(os.Getenv("SUPERVISOR_ELF_TEST_EXECUTABLES"))
	if len(executables) == 0 {
		t.Fatal("no supervisor executables were provided")
	}
	for _, executable := range executables {
		t.Run(path.Base(executable), func(t *testing.T) {
			binaryPath, err := runfiles.Rlocation(executable)
			if err != nil {
				t.Fatal(err)
			}
			binary, err := elf.Open(binaryPath)
			if err != nil {
				t.Fatal(err)
			}
			defer binary.Close()
			dependencies, err := readDependencies(binary)
			if err != nil {
				t.Fatal(err)
			}
			checkDependencies(t, executable, dependencies, libraries, make(map[string]bool))
		})
	}
}

func readDependencies(binary *elf.File) (elfDependencies, error) {
	needed, err := binary.ImportedLibraries()
	if err != nil {
		return elfDependencies{}, err
	}
	if binary.SectionByType(elf.SHT_DYNSYM) == nil {
		return elfDependencies{libraries: needed}, nil
	}
	versions, err := binary.DynamicVersionNeeds()
	return elfDependencies{libraries: needed, versions: versions}, err
}

func checkDependencies(t *testing.T, owner string, dependencies elfDependencies, libraries map[string]imageLibrary, visited map[string]bool) {
	t.Helper()
	for _, soname := range dependencies.libraries {
		library, found := libraries[soname]
		if !found {
			t.Errorf("%s needs %s, but the image has no library with that SONAME", owner, soname)
			continue
		}
		if !visited[soname] {
			visited[soname] = true
			checkDependencies(t, soname, library.dependencies, libraries, visited)
		}
	}
	for _, required := range dependencies.versions {
		library, found := libraries[required.Name]
		if !found {
			t.Errorf("%s needs versioned library %s, but it is missing from the image", owner, required.Name)
			continue
		}
		for _, version := range required.Needs {
			if !library.versions[version.Dep] {
				t.Errorf("%s needs %s from %s, but the image's library does not define it", owner, version.Dep, required.Name)
			}
		}
	}
}

func imageLibraries(t *testing.T, image string) map[string]imageLibrary {
	t.Helper()
	var index struct {
		Manifests []descriptor `json:"manifests"`
	}
	readJSON(t, filepath.Join(image, "index.json"), &index)
	if len(index.Manifests) != 1 {
		t.Fatalf("expected one platform manifest in %s, got %d", image, len(index.Manifests))
	}
	var manifest struct {
		Layers []descriptor `json:"layers"`
	}
	readJSON(t, blobPath(image, index.Manifests[0]), &manifest)
	files := make(map[string]imageLibrary)
	for _, layer := range manifest.Layers {
		if err := readLayerLibraries(blobPath(image, layer), layer.MediaType, files); err != nil {
			t.Fatalf("read layer %s: %v", layer.Digest, err)
		}
	}
	libraries := make(map[string]imageLibrary)
	paths := make(map[string]string)
	for name, library := range files {
		if previous, found := paths[library.soname]; found {
			t.Fatalf("image has multiple files for %s: %s and %s", library.soname, previous, name)
		}
		libraries[library.soname] = library
		paths[library.soname] = name
	}
	return libraries
}

func readLayerLibraries(blob, mediaType string, files map[string]imageLibrary) error {
	file, err := os.Open(blob)
	if err != nil {
		return err
	}
	defer file.Close()
	var reader io.Reader = file
	switch {
	case strings.HasSuffix(mediaType, "+gzip"), strings.HasSuffix(mediaType, ".gzip"):
		gzipReader, err := gzip.NewReader(file)
		if err != nil {
			return err
		}
		defer gzipReader.Close()
		reader = gzipReader
	case strings.HasSuffix(mediaType, ".tar"):
	default:
		return fmt.Errorf("unsupported layer media type %q", mediaType)
	}
	archive := tar.NewReader(reader)
	layer := make(map[string]imageLibrary)
	for {
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := path.Join("/", header.Name)
		if whiteout, ok := strings.CutPrefix(path.Base(name), ".wh."); ok {
			removed := path.Join(path.Dir(name), whiteout)
			if whiteout == ".wh..opq" {
				removed = path.Dir(name)
			}
			for filename := range files {
				if filename == removed || strings.HasPrefix(filename, strings.TrimSuffix(removed, "/")+"/") {
					delete(files, filename)
				}
			}
			continue
		}
		if header.Typeflag == tar.TypeDir {
			continue
		}
		delete(files, name)
		// Executables from the image's own layer are checked as separate
		// runfiles. Skip copying those large files into memory here.
		if header.Typeflag != tar.TypeReg || path.Dir(name) == "/usr/local/bin" || header.Size < int64(lenELFMagic) {
			continue
		}
		library, err := readImageLibrary(archive)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if library.soname != "" {
			layer[name] = library
		}
	}
	for name, library := range layer {
		files[name] = library
	}
	return nil
}

const lenELFMagic = len(elf.ELFMAG)

func readImageLibrary(reader io.Reader) (imageLibrary, error) {
	var magic [lenELFMagic]byte
	if _, err := io.ReadFull(reader, magic[:]); err != nil {
		return imageLibrary{}, err
	}
	if string(magic[:]) != elf.ELFMAG {
		return imageLibrary{}, nil
	}
	data, err := io.ReadAll(io.MultiReader(bytes.NewReader(magic[:]), reader))
	if err != nil {
		return imageLibrary{}, err
	}
	binary, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		return imageLibrary{}, err
	}
	sonames, err := binary.DynString(elf.DT_SONAME)
	if err != nil || len(sonames) == 0 {
		return imageLibrary{}, err
	}
	if len(sonames) != 1 {
		return imageLibrary{}, fmt.Errorf("expected one SONAME, got %v", sonames)
	}
	versions, err := binary.DynamicVersions()
	if err != nil {
		return imageLibrary{}, err
	}
	provided := make(map[string]bool)
	for _, version := range versions {
		provided[version.Name] = true
	}
	dependencies, err := readDependencies(binary)
	return imageLibrary{soname: sonames[0], versions: provided, dependencies: dependencies}, err
}

func blobPath(base string, blob descriptor) string {
	return filepath.Join(base, "blobs", strings.Replace(blob.Digest, ":", "/", 1))
}

func readJSON(t *testing.T, filename string, result any) {
	t.Helper()
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, result); err != nil {
		t.Fatalf("read %s: %v", filename, err)
	}
}
