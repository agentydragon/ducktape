package settings

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"buf.build/go/protovalidate"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	sampleradminpb "github.com/agentydragon/ducktape/agentplane/sampler/api/sampleradminpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
)

// DatabaseURLEnv holds the Sampler's database URL, from a Secret; the settings file never does.
const DatabaseURLEnv = "AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL"

// DatabaseURL reads the database URL from DatabaseURLEnv, which must be set.
func DatabaseURL() (string, error) {
	if value := os.Getenv(DatabaseURLEnv); value != "" {
		return value, nil
	}
	return "", fmt.Errorf("%s is required", DatabaseURLEnv)
}

// Settings wraps the typed settings file and exposes derived limits.
type Settings struct {
	*samplerconfig.Settings
	poolOnly bool
}

// MaxJournalPageEntries is the store limit for a single Events call.
const MaxJournalPageEntries = 4096

func (s Settings) ExportPageEntries() int {
	return int(s.GetHistoryExportPageEntries())
}

func (s Settings) ExportPagesPerTurn() int {
	return int(s.GetHistoryExportPagesPerTurn())
}

func (s Settings) ExportCoalesceWindow() time.Duration {
	return s.GetHistoryExportCoalesceWindow().AsDuration()
}

func (s Settings) ExportCoalesceEntries() int {
	return int(s.GetHistoryExportCoalesceEntries())
}

// LoadSettings reads the settings file at path and checks it.
func LoadSettings(path string) (Settings, error) {
	return loadSettings(path, false)
}

// LoadServiceSettings checks the pool limits before starting the Sampler.
func LoadServiceSettings(path string) (Settings, error) {
	return loadSettings(path, true)
}

func loadSettings(path string, poolOnly bool) (Settings, error) {
	config := &samplerconfig.Settings{}
	if err := protosettings.Decode(path, config); err != nil {
		return Settings{}, err
	}
	return checkedSettings(config, poolOnly)
}

// New validates an in-process configuration, including legacy test fixtures.
func New(config *samplerconfig.Settings) (Settings, error) {
	return checkedSettings(config, false)
}

func checkedSettings(config *samplerconfig.Settings, poolOnly bool) (Settings, error) {
	if err := protovalidate.Validate(config); err != nil {
		return Settings{}, violations(err)
	}
	s := Settings{Settings: config, poolOnly: poolOnly}
	return s, s.validate()
}

// PoolOnly reports whether the serving binary disabled the legacy backend.
// CLEANUP(added 2027-01-02): drop this switch with the legacy host implementation.
func (s Settings) PoolOnly() bool { return s.poolOnly }

// violations names a protovalidate failure's fields and rule IDs, never the values: a setting can be a credential.
func violations(err error) error {
	var invalid *protovalidate.ValidationError
	if !errors.As(err, &invalid) {
		return err
	}
	var fields, rules []string
	for _, violation := range invalid.Violations {
		var path []string
		for _, element := range violation.Proto.GetField().GetElements() {
			path = append(path, element.GetFieldName())
		}
		fields = append(fields, strings.Join(path, "."))
		rules = append(rules, violation.Proto.GetRuleId())
	}
	return invalidSettingWithCause(strings.Join(fields, ","), strings.Join(rules, ","), err)
}

func implementedCallerMethod(method string) bool {
	switch method {
	case harnesshostpb.HarnessHost_CreateSession_FullMethodName,
		harnesshostpb.HarnessHost_SubmitInput_FullMethodName,
		harnesshostpb.HarnessHost_ChangeModel_FullMethodName,
		harnesshostpb.HarnessHost_ChangeReasoningEffort_FullMethodName,
		harnesshostpb.HarnessHost_InterruptTurn_FullMethodName,
		harnesshostpb.HarnessHost_ListSessions_FullMethodName,
		harnesshostpb.HarnessHost_WatchSessions_FullMethodName,
		sampleradminpb.SamplerAdminService_Compact_FullMethodName,
		sampleradminpb.SamplerAdminService_RecoverSession_FullMethodName:
		return true
	default:
		return false
	}
}

// ServiceCallersFor returns only the exact service peers admitted to method.
func (s Settings) ServiceCallersFor(method string) []string {
	var callers []string
	for id, grant := range s.GetServiceCallerMethods().GetCallers() {
		if slices.Contains(grant.GetMethods(), method) {
			callers = append(callers, id)
		}
	}
	return callers
}

// BufferLimits holds per-binding queue capacity and per-checkpoint retention budgets.
type BufferLimits struct {
	JournalQueueEvents, WorkingSetBytes, WorkingSetEntries int
}

func (s Settings) Buffers() BufferLimits {
	b := s.GetBufferLimits()
	return BufferLimits{
		JournalQueueEvents: int(b.GetCodeModeJournalQueueEvents()),
		WorkingSetBytes:    int(b.GetContentWorkingSetBytes()),
		WorkingSetEntries:  int(b.GetContentWorkingSetEntries()),
	}
}

// ToolBudgets applies to nested executor tools and model-facing Code Mode output.
type ToolBudgets struct {
	ForegroundYieldMS, BackgroundYieldMS  uint64
	ViewImageBytes, PromptImageInputBytes int
	CodeModeDefaultOutputTokens           int
}

func (s Settings) Tools() ToolBudgets {
	b := s.GetToolBudgets()
	return ToolBudgets{
		ForegroundYieldMS:           uint64(b.GetForegroundYieldMs()),
		BackgroundYieldMS:           uint64(b.GetBackgroundYieldMs()),
		ViewImageBytes:              int(b.GetViewImageBytes()),
		PromptImageInputBytes:       int(b.GetPromptImageInputBytes()),
		CodeModeDefaultOutputTokens: int(b.GetCodeModeDefaultOutputTokens()),
	}
}
