package settings

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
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

// Settings is the settings file (agentplane/sampler/config.proto), never nil. The wrapper holds no state of its own; it
// adds the derived accessors: fallbacks between settings, durations, and the Sampler's event-block defaults.
type Settings struct {
	*samplerconfig.Settings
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
	config := &samplerconfig.Settings{}
	if err := protosettings.Decode(path, config); err != nil {
		return Settings{}, err
	}
	return New(config)
}

// New checks config's protovalidate rules and the rules config.proto can't state.
func New(config *samplerconfig.Settings) (Settings, error) {
	if err := protovalidate.Validate(config); err != nil {
		return Settings{}, violations(err)
	}
	s := Settings{config}
	return s, s.validate()
}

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

// BufferLimits holds per-binding queue capacity and per-checkpoint retention budgets.
type BufferLimits struct {
	JournalQueueEvents, WorkingSetBytes, WorkingSetEntries int
}

func (s Settings) Buffers() BufferLimits {
	b := s.GetBufferLimits()
	if b == nil {
		// Settings projected before the buffer limits rollout.
		return BufferLimits{JournalQueueEvents: 256, WorkingSetBytes: 1 << 20, WorkingSetEntries: 1024}
	}
	return BufferLimits{
		JournalQueueEvents: int(b.GetCodeModeJournalQueueEvents()),
		WorkingSetBytes:    int(b.GetContentWorkingSetBytes()),
		WorkingSetEntries:  int(b.GetContentWorkingSetEntries()),
	}
}

// ToolBudgets applies to nested executor tools and inline Code Mode images.
type ToolBudgets struct {
	ForegroundYieldMS, BackgroundYieldMS  uint64
	ViewImageBytes, PromptImageInputBytes int
}

func DefaultToolBudgets() ToolBudgets {
	return ToolBudgets{ForegroundYieldMS: 30_000, BackgroundYieldMS: 300_000, ViewImageBytes: 32 << 20, PromptImageInputBytes: 1 << 30}
}

func (s Settings) Tools() ToolBudgets {
	b := s.GetToolBudgets()
	if b == nil {
		return DefaultToolBudgets()
	}
	return ToolBudgets{ForegroundYieldMS: uint64(b.GetForegroundYieldMs()), BackgroundYieldMS: uint64(b.GetBackgroundYieldMs()), ViewImageBytes: int(b.GetViewImageBytes()), PromptImageInputBytes: int(b.GetPromptImageInputBytes())}
}
