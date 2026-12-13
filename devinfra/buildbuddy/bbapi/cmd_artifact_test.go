package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bbapipb "github.com/agentydragon/ducktape/devinfra/buildbuddy/bbapi/proto"
	bespb "github.com/buildbuddy-io/buildbuddy/proto/build_event_stream"
	"google.golang.org/protobuf/proto"
)

// A BES stream in the shape BuildBuddy serves it, exercising the indirection a
// build output sits behind: target -> output group -> file set -> (file set) ->
// files. Set "outer" nests "inner" because Bazel shares subsets between targets
// rather than repeating their files.
const besStream = `[
 {"id":{"namedSet":{"id":"inner"}},
  "namedSetOfFiles":{"files":[
    {"name":"skills/backtrace/backtrace.skill","uri":"bytestream://host/blobs/aaa/12","digest":"aaa","length":"12"}]}},
 {"id":{"namedSet":{"id":"outer"}},
  "namedSetOfFiles":{"files":[
    {"name":"gnome/gterm_theme/gterm_theme.whl","uri":"bytestream://host/blobs/bbb/34","digest":"bbb","length":"34"}],
   "fileSets":[{"id":"inner"}]}},
 {"id":{"namedSet":{"id":"lint"}},
  "namedSetOfFiles":{"files":[
    {"name":"skills/backtrace/report.txt","uri":"bytestream://host/blobs/ccc/5","digest":"ccc","length":"5"}]}},
 {"id":{"namedSet":{"id":"transitioned"}},
  "namedSetOfFiles":{"files":[
    {"pathPrefix":["bazel-out","k8-fastbuild-ST-abc","bin"],"name":"util/testing/frontend_visual/assets/frozen_clock.js","uri":"bytestream://host/blobs/eee/9","digest":"eee","length":"9"},
    {"name":"util/testing/frontend_visual/assets/frozen_clock.js","uri":"bytestream://host/blobs/fff/9","digest":"fff","length":"9"}]}},
 {"id":{"targetCompleted":{"label":"//util/testing:clock"}},
  "completed":{"success":true,"outputGroup":[{"name":"default","fileSets":[{"id":"transitioned"}]}]}},
 {"id":{"targetCompleted":{"label":"//skills/backtrace:backtrace_skill"}},
  "completed":{"success":true,"outputGroup":[
    {"name":"default","fileSets":[{"id":"outer"}]},
    {"name":"rules_lint_report","fileSets":[{"id":"lint"}]}]}},
 {"id":{"testResult":{"label":"//devinfra/ci:test_release_content_hash"}},
  "testResult":{"testActionOutput":[
    {"name":"test.log","uri":"bytestream://host/blobs/ddd/7","digest":"ddd","length":"7"}]}}
]`

func parseOrFail(t *testing.T, stream string) []artifact {
	t.Helper()
	got, err := parseArtifacts([]byte(stream))
	if err != nil {
		t.Fatalf("parseArtifacts: %v", err)
	}
	return got.files
}

func find(artifacts []artifact, name string) (artifact, bool) {
	for _, a := range artifacts {
		if a.GetFile().GetName() == name {
			return a, true
		}
	}
	return artifact{}, false
}

func TestParseArtifactsFindsBuildOutputs(t *testing.T) {
	got := parseOrFail(t, besStream)
	a, ok := find(got, "gnome/gterm_theme/gterm_theme.whl")
	if !ok {
		t.Fatalf("build output missing from %d artifacts", len(got))
	}
	if a.Kind != kindBuild || a.label() != "//skills/backtrace:backtrace_skill" || a.OutputGroup != "default" {
		t.Errorf("got %+v", a)
	}
	if a.GetFile().GetDigest() != "bbb" || a.GetFile().GetLength() != 34 {
		t.Errorf("digest/size not carried through: %+v", a)
	}
}

func TestParseArtifactsFollowsNestedFileSets(t *testing.T) {
	// The .skill lives in a set the target only reaches via another set; missing
	// it would silently hide most outputs of any non-trivial target.
	if _, ok := find(parseOrFail(t, besStream), "skills/backtrace/backtrace.skill"); !ok {
		t.Error("nested file set was not walked")
	}
}

func TestParseArtifactsKeepsTestOutputs(t *testing.T) {
	a, ok := find(parseOrFail(t, besStream), "test.log")
	if !ok {
		t.Fatal("test output lost")
	}
	if a.Kind != kindTest || a.OutputGroup != "" {
		t.Errorf("got %+v", a)
	}
}

func TestParseArtifactsSeparatesOutputGroups(t *testing.T) {
	// Aspects add their own groups, so a caller must be able to tell a target's
	// real outputs from its lint report.
	a, ok := find(parseOrFail(t, besStream), "skills/backtrace/report.txt")
	if !ok {
		t.Fatal("lint output missing")
	}
	if a.OutputGroup != "rules_lint_report" {
		t.Errorf("output group = %q", a.OutputGroup)
	}
}

func TestParseArtifactsDoesNotRepeatSharedFiles(t *testing.T) {
	seen := map[string]int{}
	for _, a := range parseOrFail(t, besStream) {
		encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(a.Artifact)
		if err != nil {
			t.Fatal(err)
		}
		seen[string(encoded)]++
	}
	for a, n := range seen {
		if n > 1 {
			t.Errorf("artifact repeated %d times: %+v", n, a)
		}
	}
}

func TestParseArtifactsKeepsFilesDistinctByPathPrefix(t *testing.T) {
	// A source file and the generated file of the same name differ only by prefix
	// (as do outputs of a configuration transition), so dropping the prefix would
	// silently collapse them into one and hand callers the wrong bytes.
	var got []artifact
	for _, a := range parseOrFail(t, besStream) {
		if a.GetFile().GetName() == "util/testing/frontend_visual/assets/frozen_clock.js" {
			got = append(got, a)
		}
	}
	if len(got) != 2 {
		t.Fatalf("want 2 same-named files, got %d: %+v", len(got), got)
	}
	prefixes := map[string]string{strings.Join(got[0].GetFile().GetPathPrefix(), "/"): got[0].GetFile().GetDigest(), strings.Join(got[1].GetFile().GetPathPrefix(), "/"): got[1].GetFile().GetDigest()}
	if prefixes["bazel-out/k8-fastbuild-ST-abc/bin"] != "eee" || prefixes[""] != "fff" {
		t.Errorf("prefix/digest pairing wrong: %+v", prefixes)
	}
}

func TestFilterKind(t *testing.T) {
	got := parseOrFail(t, besStream)
	build, err := filterKind(got, kindBuild)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range build {
		if a.Kind != kindBuild {
			t.Errorf("kind filter leaked %+v", a)
		}
	}
	if len(build) == 0 || len(build) == len(got) {
		t.Errorf("filter kept %d of %d", len(build), len(got))
	}
	if all, err := filterKind(got, ""); err != nil || len(all) != len(got) {
		t.Errorf("empty kind must keep everything: %d/%d %v", len(all), len(got), err)
	}
	if _, err := filterKind(got, "logs"); err == nil {
		t.Error("an unknown kind must be an error, not an empty result")
	}
}

// A sharded target reports one result per shard, each with a test.log of the same name; only the result's id
// and status tell them apart. Shards count from 1, as they do in real streams. The summary, last, says how
// many there were.
const shardedStream = `[
 {"id":{"testResult":{"label":"//pkg:visual","run":1,"shard":1,"attempt":1}},
  "testResult":{"status":"PASSED","testActionOutput":[
    {"name":"test.log","uri":"bytestream://host/blobs/s1/1","digest":"s1","length":"1"},
    {"name":"test.xml","uri":"bytestream://host/blobs/x1/1","digest":"x1","length":"1"}]}},
 {"id":{"testResult":{"label":"//pkg:visual","run":1,"shard":2,"attempt":1}},
  "testResult":{"status":"FAILED","testActionOutput":[
    {"name":"test.log","uri":"bytestream://host/blobs/s2/1","digest":"s2","length":"1"}]}},
 {"id":{"testResult":{"label":"//pkg:visual","run":1,"shard":3,"attempt":1}},
  "testResult":{"status":"PASSED","testActionOutput":[
    {"name":"test.log","uri":"bytestream://host/blobs/s3/1","digest":"s3","length":"1"}]}},
 {"id":{"testResult":{"label":"//pkg:other","run":1,"shard":1,"attempt":1}},
  "testResult":{"status":"PASSED","testActionOutput":[
    {"name":"test.log","uri":"bytestream://host/blobs/o1/1","digest":"o1","length":"1"}]}},
 {"id":{"testSummary":{"label":"//pkg:visual"}},
  "testSummary":{"overallStatus":"FAILED","shardCount":3,"runCount":1}}
]`

func logsOf(artifacts []artifact, label string) []artifact {
	var logs []artifact
	for _, a := range artifacts {
		if a.label() == label && a.GetFile().GetName() == "test.log" {
			logs = append(logs, a)
		}
	}
	return logs
}

func describeAll(artifacts []artifact) []string {
	var described []string
	for _, a := range artifacts {
		described = append(described, a.describe())
	}
	return described
}

func TestParseArtifactsKeepsShardsApart(t *testing.T) {
	// Three logs named alike, which a reader told apart by nothing would take for one.
	got := describeAll(logsOf(parseOrFail(t, shardedStream), "//pkg:visual"))
	want := []string{
		"//pkg:visual (shard 1/3, PASSED)  test.log",
		"//pkg:visual (shard 2/3, FAILED)  test.log",
		"//pkg:visual (shard 3/3, PASSED)  test.log",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("log %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestUnshardedTargetsAreNotDescribedAsShards(t *testing.T) {
	// With no summary there is no shard count, and a lone result has no shard worth naming.
	other := logsOf(parseOrFail(t, shardedStream), "//pkg:other")
	if len(other) != 1 || other[0].result() != "" || other[0].describe() != "//pkg:other (PASSED)  test.log" {
		t.Errorf("got %+v", other)
	}
}

func TestFailedMeansAResultThatDidNotPass(t *testing.T) {
	for status, want := range map[string]bool{
		"FAILED": true, "TIMEOUT": true, "INCOMPLETE": true, "REMOTE_FAILURE": true,
		"PASSED": false, "FLAKY": false, "NO_STATUS": false, "": false,
	} {
		if got := (artifact{&bbapipb.Artifact{Kind: kindTest, Status: bespb.TestStatus(bespb.TestStatus_value[status])}}).failed(); got != want {
			t.Errorf("failed() for %q = %v, want %v", status, got, want)
		}
	}
	if (artifact{&bbapipb.Artifact{Kind: kindBuild, Status: bespb.TestStatus_FAILED}}).failed() {
		t.Error("a build artifact has no test result to have failed")
	}
}

func TestFilterResults(t *testing.T) {
	all := append(parseOrFail(t, besStream), parseOrFail(t, shardedStream)...)
	if got := filterResults(all, 0, false); len(got) != len(all) {
		t.Errorf("no filter must keep everything, build artifacts too: %d of %d", len(got), len(all))
	}
	second := filterResults(all, 2, false)
	if len(second) != 1 || second[0].GetId().GetTestResult().GetShard() != 2 || second[0].Kind != kindTest {
		t.Errorf("shard 2 = %+v", second)
	}
	failed := filterResults(all, 0, true)
	if len(failed) != 1 || failed[0].GetStatus().String() != "FAILED" {
		t.Errorf("failed = %+v", failed)
	}
	if got := filterResults(all, 3, true); len(got) != 0 {
		t.Errorf("shard 3 passed, so it cannot also be the failed one: %+v", got)
	}
}

func TestDownloadNamesKeepShardLogsFromOverwritingEachOther(t *testing.T) {
	arts := parseOrFail(t, shardedStream)
	names := downloadNames(arts)
	seen := map[string]bool{}
	for i, name := range names {
		if seen[name] {
			t.Errorf("%q would be written twice", name)
		}
		seen[name] = true
		if arts[i].GetFile().GetName() == "test.xml" && name != "test.xml" {
			t.Errorf("a name nothing else shares stays as it is, got %q", name)
		}
	}
	if !seen["pkg_visual__shard_2_of_3__test.log"] || !seen["pkg_other__test.log"] {
		t.Errorf("names do not say where each came from: %v", names)
	}
}

func TestDownloadNamesLastResortKeepsEveryFile(t *testing.T) {
	// Nothing about these tells them apart but their prefix, which the name does not carry.
	arts := []artifact{artifactForTest("//a:b", "x/out.txt"), artifactForTest("//a:b", "y/out.txt")}
	if names := downloadNames(arts); names[0] == names[1] {
		t.Errorf("names collide: %v", names)
	}
}

func TestAvailableLabelsCountTargetsOnceAcrossFiles(t *testing.T) {
	var files []artifact
	for _, label := range []string{"//a", "//b", "//c", "//d", "//e", "//f", "//g"} {
		files = append(files, artifactForTest(label, "test.log"), artifactForTest(label, "test.xml"))
	}
	if got := availableLabels(files); !strings.Contains(got, "//e") || strings.Contains(got, "//f") || !strings.Contains(got, "2 more labels") {
		t.Fatalf("expected five distinct suggestions and two remaining labels, got %q", got)
	}
}

func TestNearArtifacts(t *testing.T) {
	arts := []artifact{
		artifactForTest("//v:visual", "test.outputs/session_recovery_tools_open-actual.png"),
		artifactForTest("//v:visual", "test.outputs/session-shell-calls-actual.png"),
	}
	// A name guessed with the other of '-' and '_' than the output uses.
	near := nearArtifacts(arts, "session-recovery-tools-open-actual.png", 5)
	if len(near) != 1 || near[0].GetFile().GetName() != arts[0].GetFile().GetName() {
		t.Errorf("near = %+v", near)
	}
	if got := nearArtifacts(arts, "nothing-like-it", 5); len(got) != 0 {
		t.Errorf("near = %+v", got)
	}
	if got := nearArtifacts(arts, "*.png", 5); got != nil {
		t.Errorf("a glob names what it means: %+v", got)
	}
}

func TestRunnerArtifactsIncludeChildTargetsAndRunnerUploads(t *testing.T) {
	streams := map[string]string{
		"runner": `[
            {"children":[{"childInvocationCompleted":{"invocationId":"bazel"}}]},
            {"id":{"targetCompleted":{"label":"steps[0]"}},"completed":{"outputGroup":[{"fileSets":[{"id":"command-0"}]}]}},
            {"id":{"namedSet":{"id":"command-0"}},"namedSetOfFiles":{"files":[{"name":"generated.patch","uri":"bytestream://host/blobs/abc/7"}]}}
        ]`,
		"bazel": besStream,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stream, ok := streams[r.URL.Query().Get("invocation_id")]
		if !ok || r.URL.Query().Get("artifact") != "raw_json" {
			http.Error(w, "unexpected invocation", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, stream)
	}))
	defer server.Close()

	files, err := listArtifactsResolved(&client{baseURL: server.URL, http: server.Client()}, "runner")
	if err != nil {
		t.Fatal(err)
	}
	patch, err := resolveArtifact(files, "steps[0]/generated.patch")
	if err != nil || patch.GetInvocationId() != "runner" {
		t.Fatalf("runner patch: %v, %v", patch, err)
	}
	log, err := resolveArtifact(files, "test.log")
	if err != nil || log.GetInvocationId() != "bazel" {
		t.Fatalf("child test log: %v, %v", log, err)
	}
}

func TestDownloadAllReportsMissingBlobAndSavesRemainingFiles(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("bytestream_url") == "bytestream://host/blobs/missing/4" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, "kept")
	}))
	defer server.Close()
	var files []artifact
	for _, name := range []string{"missing", "available"} {
		a := artifactForTest("//example:outputs", name)
		a.File.File = &bespb.File_Uri{Uri: "bytestream://host/blobs/" + name + "/4"}
		files = append(files, a)
	}
	dir := t.TempDir()
	err := downloadAll(&client{baseURL: server.URL, http: server.Client()}, files, dir)
	if err == nil || !strings.Contains(err.Error(), "//example:outputs/missing") {
		t.Fatalf("download error = %v, want the missing artifact's name", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "available"))
	if err != nil || string(got) != "kept" {
		t.Fatalf("later download = %q, %v", got, err)
	}
}

func TestArtifactAndToolLogDownloadsIncludeInvocationID(t *testing.T) {
	const (
		invocationID = "old-invocation-id"
		uri          = "bytestream://cache.example/instance/blobs/abc123/7"
		payload      = "log data"
	)

	artifactStream := `[{"id":{"testResult":{"label":"//pkg:test"}},"testResult":{"testActionOutput":[{"name":"test.log","uri":"` + uri + `","length":"7"}]}}]`
	toolLogStream := `[{"buildToolLogs":{"log":[{"name":"command.profile.gz","uri":"` + uri + `"}]}}]`
	for _, test := range []struct {
		name       string
		stream     string
		downloaded func(*testing.T, *client) ([]byte, error)
	}{
		{
			name:   "artifact cat",
			stream: artifactStream,
			downloaded: func(t *testing.T, c *client) ([]byte, error) {
				artifacts, err := listArtifactsResolved(c, invocationID)
				if err != nil {
					return nil, err
				}
				if len(artifacts) != 1 {
					t.Fatalf("got %d artifacts, want 1", len(artifacts))
				}
				return captureStdout(t, func() error { return printOutput(c, artifacts[0]) })
			},
		},
		{
			name:   "artifact download",
			stream: artifactStream,
			downloaded: func(t *testing.T, c *client) ([]byte, error) {
				artifacts, err := listArtifactsResolved(c, invocationID)
				if err != nil {
					return nil, err
				}
				if len(artifacts) != 1 {
					t.Fatalf("got %d artifacts, want 1", len(artifacts))
				}
				path := filepath.Join(t.TempDir(), "test.log")
				if err := saveOutput(c, artifacts[0], path); err != nil {
					return nil, err
				}
				return os.ReadFile(path)
			},
		},
		{
			name:   "tool log",
			stream: toolLogStream,
			downloaded: func(t *testing.T, c *client) ([]byte, error) {
				logs, err := listToolLogs(c, invocationID)
				if err != nil {
					return nil, err
				}
				if len(logs) != 1 {
					t.Fatalf("got %d tool logs, want 1", len(logs))
				}
				return readOutput(c, logs[0])
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query := r.URL.Query()
				if r.URL.Path != "/file/download" {
					t.Errorf("request path = %q, want /file/download", r.URL.Path)
					http.Error(w, "unexpected path", http.StatusBadRequest)
					return
				}
				if query.Get("artifact") == "raw_json" {
					if query.Get("invocation_id") != invocationID {
						t.Errorf("raw BES invocation_id = %q, want %q", query.Get("invocation_id"), invocationID)
						http.Error(w, "missing invocation_id", http.StatusBadRequest)
						return
					}
					_, _ = io.WriteString(w, test.stream)
					return
				}
				if query.Get("invocation_id") == "" {
					http.Error(w, "Missing invocation_id param", http.StatusBadRequest)
					return
				}
				if got := query.Get("invocation_id"); got != invocationID {
					t.Errorf("download invocation_id = %q, want %q", got, invocationID)
					http.Error(w, "wrong invocation_id", http.StatusBadRequest)
					return
				}
				if got := query.Get("bytestream_url"); got != uri {
					t.Errorf("bytestream_url = %q, want %q", got, uri)
					http.Error(w, "wrong bytestream_url", http.StatusBadRequest)
					return
				}
				_, _ = io.WriteString(w, payload)
			}))
			defer server.Close()

			c := &client{baseURL: server.URL, http: server.Client()}
			got, err := test.downloaded(t, c)
			if err != nil {
				t.Fatalf("download: %v", err)
			}
			if !bytes.Equal(got, []byte(payload)) {
				t.Errorf("downloaded %q, want %q", got, payload)
			}
		})
	}
}

func TestParseArtifactsPreservesNativeFileAndConfiguration(t *testing.T) {
	stream := `[
 {"id":{"testResult":{"label":"//pkg:test","configuration":{"id":"one"},"shard":1}},
  "testResult":{"status":"PASSED","testActionOutput":[{"name":"test.log","contents":"aGk=","pathPrefix":["logs"],"digest":"abc","length":"2"}]}},
 {"id":{"testSummary":{"label":"//pkg:test","configuration":{"id":"one"}}},"testSummary":{"shardCount":2}},
 {"id":{"testSummary":{"label":"//pkg:test","configuration":{"id":"two"}}},"testSummary":{"shardCount":7}}
]`
	got := parseOrFail(t, stream)
	if len(got) != 1 {
		t.Fatalf("got %d artifacts", len(got))
	}
	a := got[0]
	if a.GetId().GetTestResult().GetConfiguration().GetId() != "one" || a.GetTestSummary().GetShardCount() != 2 {
		t.Errorf("artifact lost its configuration: %v", a.Artifact)
	}
	want := &bespb.File{Name: "test.log", PathPrefix: []string{"logs"}, Digest: "abc", Length: 2, File: &bespb.File_Contents{Contents: []byte("hi")}}
	if !proto.Equal(a.GetFile(), want) {
		t.Errorf("native file = %v, want %v", a.GetFile(), want)
	}
}

func TestAllToolLogsKeepBothFilesWithSameBaseName(t *testing.T) {
	dir := t.TempDir()
	var logs []toolLog
	for _, child := range []string{"compile", "link"} {
		log := toolLogForTest("inv", child+"/trace")
		log.File.File = &bespb.File_Contents{Contents: []byte(child)}
		logs = append(logs, log)
	}
	if err := downloadAll(nil, logs, dir); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"inv-trace": "compile", "inv-trace.2": "link"} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
			t.Errorf("read %s = %q, %v, want %s", name, got, err, want)
		}
	}
}

func TestInlineArtifactNeedsNoByteStream(t *testing.T) {
	files := parseOrFail(t, `[{"id":{"testResult":{"label":"//pkg:test"}},"testResult":{"testActionOutput":[{"name":"test.log","contents":"bG9n"}]}}]`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("inline content triggered a download")
		http.NotFound(w, r)
	}))
	defer server.Close()
	c := &client{baseURL: server.URL, http: server.Client()}
	got, err := captureStdout(t, func() error { return catArtifact(c, files, "test.log") })
	if err != nil || string(got) != "log" {
		t.Fatalf("cat inline log = %q, %v", got, err)
	}
}
