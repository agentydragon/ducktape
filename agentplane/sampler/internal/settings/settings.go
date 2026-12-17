package settings

import (
	"errors"
	"os"
	"strings"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
)

// databaseURLEnv overrides the settings file's database_url with the Secret-backed URL.
const databaseURLEnv = "AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL"

// Settings is the settings file (agentplane/sampler/config.proto), never nil. The wrapper holds no state of its own; it
// adds the derived accessors: fallbacks between settings, durations, and the Sampler's event-block defaults.
type Settings struct {
	*samplerconfig.Settings
}

// MaxJournalPageEntries is the store limit for a single Events call.
const MaxJournalPageEntries = 4096

// HTTPBodyCapture is http_body_capture, else the deprecated keep_http_bodies_after_export and omit_http_body_capture.
func (s Settings) HTTPBodyCapture() samplerconfig.HttpBodyCapture {
	switch {
	case s.HttpBodyCapture != nil:
		return s.GetHttpBodyCapture()
	case s.GetOmitHttpBodyCapture():
		return samplerconfig.HttpBodyCapture_HTTP_BODY_CAPTURE_OMIT
	case s.GetKeepHttpBodiesAfterExport():
		return samplerconfig.HttpBodyCapture_HTTP_BODY_CAPTURE_KEEP
	default:
		return samplerconfig.HttpBodyCapture_HTTP_BODY_CAPTURE_RELEASE_AFTER_EXPORT
	}
}

// HTTPBodyReleaseTarget pins each pending body to the History destination configured at capture.
func (s Settings) HTTPBodyReleaseTarget() string {
	if s.HTTPBodyCapture() == samplerconfig.HttpBodyCapture_HTTP_BODY_CAPTURE_KEEP {
		return ""
	}
	return s.GetHistoryTarget()
}

// ExecutorGateway is gateway, else the deprecated gateway_target and gateway_tls; nil for a direct executor.
func (s Settings) ExecutorGateway() *samplerconfig.Gateway {
	if gateway := s.GetGateway(); gateway != nil {
		return gateway
	}
	if s.GatewayTarget == nil {
		return nil
	}
	return &samplerconfig.Gateway{Target: s.GatewayTarget, Tls: s.GatewayTls}
}

// DirectExecutorAddress is insecure_localtest_direct_executor's target, else the deprecated direct_executor_target; ""
// with a Gateway.
func (s Settings) DirectExecutorAddress() string {
	if direct := s.GetInsecureLocaltestDirectExecutor(); direct != nil {
		return direct.GetTarget()
	}
	return s.GetDirectExecutorTarget()
}

// HTTPBodyDeleteBatchSize keeps acknowledgement deletion bounded. Existing settings use
// history_export_page_entries for this batch when the dedicated override is absent.
func (s Settings) HTTPBodyDeleteBatchSize() int {
	if s.HttpBodyGcBatchSize == nil {
		return s.ExportPageEntries()
	}
	return int(s.GetHttpBodyGcBatchSize())
}

// HTTPBodyGCInterval is only active while the sampler is configured to release bodies to History.
func (s Settings) HTTPBodyGCInterval() time.Duration {
	if s.HTTPBodyReleaseTarget() == "" {
		return 0
	}
	return protosettings.Duration(s.GetHttpBodyGcInterval(), s.GetHttpBodyGcIntervalS(), time.Second)
}

func (s Settings) SkipHTTPBodyCapture() bool {
	capture := s.HTTPBodyCapture()
	return capture == samplerconfig.HttpBodyCapture_HTTP_BODY_CAPTURE_OMIT ||
		(s.GetHistoryTarget() == "" && capture != samplerconfig.HttpBodyCapture_HTTP_BODY_CAPTURE_KEEP)
}

func (s Settings) ExportPageEntries() int {
	return int(s.GetHistoryExportPageEntries())
}

func (s Settings) ExportPagesPerTurn() int {
	return int(s.GetHistoryExportPagesPerTurn())
}

func (s Settings) ExportCoalesceWindow() time.Duration {
	return protosettings.Duration(s.GetHistoryExportCoalesceWindow(), s.GetHistoryExportCoalesceWindowMs(), time.Millisecond)
}

func (s Settings) ExportCoalesceEntries() int {
	return int(s.GetHistoryExportCoalesceEntries())
}

// LoadSettings reads the settings file at path, lets the environment supply database_url, and checks the result.
func LoadSettings(path string) (Settings, error) {
	config := &samplerconfig.Settings{}
	if err := protosettings.Decode(path, config); err != nil {
		return Settings{}, err
	}
	if databaseURL, ok := os.LookupEnv(databaseURLEnv); ok {
		config.DatabaseUrl = &databaseURL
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
