package orchestrationv1

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1/contract"
)

// Preset is one reviewed launch preset, as the launch_sandbox and create_session fields it stands for.
type Preset struct {
	Title         string        `json:"title"`
	Launch        PresetLaunch  `json:"launch"`
	CreateSession PresetSession `json:"create_session"`
}

// PresetLaunch are launch_sandbox fields. An absent one is absent from the result too, so the fields copy into
// arguments as they are.
type PresetLaunch struct {
	Template   string   `json:"template"`
	PolicySets []string `json:"policy_sets,omitempty"`
	InboxTags  []string `json:"inbox_tags,omitempty"`
}

// CLEANUP(added 2026-12-26): Remove once all Action Service settings omit
// launch.bootstrap. Accept the retired key only on settings input, never in
// Action arguments or the presets returned to callers.
func (p *PresetLaunch) UnmarshalJSON(data []byte) error {
	type launch PresetLaunch
	var stored struct {
		launch
		Bootstrap string `json:"bootstrap"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&stored); err != nil {
		return err
	}
	*p = PresetLaunch(stored.launch)
	return nil
}

// PresetSession are create_session fields.
type PresetSession struct {
	Spec        contract.SessionSpec `json:"spec"`
	SetupScript string               `json:"setup_script,omitempty"`
}

// PresetList is the result of list_launch_presets.
type PresetList struct {
	Presets map[string]Preset `json:"presets"`
}

// parsePresets reads the binding's presets, refusing a field no preset has and a preset that could not fill its
// Actions' required arguments.
func parsePresets(document json.RawMessage) (map[string]Preset, error) {
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.DisallowUnknownFields()
	var presets map[string]Preset
	if err := decoder.Decode(&presets); err != nil {
		return nil, fmt.Errorf("presets: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("presets must be one JSON object")
	}
	for _, name := range slices.Sorted(maps.Keys(presets)) {
		preset := presets[name]
		spec := preset.CreateSession.Spec
		if _, err := spec.Harness.Proto(); err != nil {
			return nil, fmt.Errorf("preset %s: create_session.spec.harness must name a harness", name)
		}
		if preset.Title == "" || preset.Launch.Template == "" || spec.Model == "" || spec.Cwd == "" {
			return nil, fmt.Errorf("preset %s: title, launch.template, create_session.spec.model and cwd are required", name)
		}
	}
	return presets, nil
}
