package chatcompletions

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"text/template"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/tooloutput"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
)

const (
	userMessageFramingTokens = 5
	userTruncationMarker     = " [truncated] "
)

// ValidateCompaction checks what config.proto can't: that both templates render, and the replacement keeps the
// summary verbatim.
func ValidateCompaction(config *samplerconfig.ChatCompaction) error {
	if _, err := summaryPrompt(config); err != nil {
		return err
	}
	_, err := replacementMessage(config, "compaction template validation marker")
	return err
}

func summaryPrompt(config *samplerconfig.ChatCompaction) (string, error) {
	return renderTemplate("summary_prompt_template", config.GetSummaryPromptTemplate(), struct{ KeepRecentTokens int }{int(config.GetKeepRecentTokens())})
}

func replacementMessage(config *samplerconfig.ChatCompaction, summary string) (message, error) {
	text, err := renderTemplate("replacement.template", config.GetReplacement().GetTemplate(), struct {
		Summary          string
		KeepRecentTokens int
	}{summary, int(config.GetKeepRecentTokens())})
	if err != nil {
		return message{}, err
	}
	if !strings.Contains(text, summary) {
		return message{}, errors.New("compaction replacement template must include the summary verbatim")
	}
	return message{Role: replacementRole(config.GetReplacement()), Content: text}, nil
}

// ReplacementRole is the compaction replacement message's role, or "" when message_role is unset.
func replacementRole(replacement *samplerconfig.ChatCompactionReplacement) Role {
	switch replacement.GetMessageRole() {
	case samplerconfig.ChatRole_CHAT_ROLE_ASSISTANT:
		return RoleAssistant
	case samplerconfig.ChatRole_CHAT_ROLE_USER:
		return RoleUser
	default:
		return ""
	}
}

func renderTemplate(name, source string, data any) (string, error) {
	compiled, err := template.New(name).Parse(source)
	if err != nil {
		return "", err
	}
	var text strings.Builder
	if err := compiled.Execute(&text, data); err != nil {
		return "", err
	}
	if strings.TrimSpace(text.String()) == "" {
		return "", errors.New(name + " renders empty text")
	}
	return text.String(), nil
}

type CompactionPlan struct {
	originalSize     int
	users            []message
	config           *samplerconfig.ChatCompaction
	toolResultImages bool
}

func (m message) isCompactionHandoff() bool {
	return m.Origin.Kind == protocol.RecordOriginCompaction || m.CompactionGenerated
}

func (m message) isAuthoredUser() bool {
	if m.Role != RoleUser || m.isCompactionHandoff() {
		return false
	}
	return m.Origin.Kind == protocol.RecordOriginUserInput || m.Origin.Kind == protocol.RecordOriginUnknown
}

func userMessageTokens(text string) int {
	return userMessageFramingTokens + tooloutput.ApproxTokenCountBytes(len(text))
}

func (c *Context) CanCompact(keepRecentTokens int) bool {
	for _, m := range c.messages {
		if m.isCompactionHandoff() || m.Role == RoleSystem {
			continue
		}
		if !m.isAuthoredUser() {
			return true
		}
		keepRecentTokens -= userMessageTokens(m.Content)
		if keepRecentTokens < 0 {
			return true
		}
	}
	return false
}

func (c *Context) recentUsers(tokens int) []message {
	var retained []message
	for _, m := range slices.Backward(c.messages) {
		if !m.isAuthoredUser() {
			continue
		}
		cost := userMessageTokens(m.Content)
		if cost > tokens {
			text := tooloutput.TruncateTextWithinTokenBudget(m.Content, tokens-userMessageFramingTokens, userTruncationMarker)
			if text != "" {
				m.Content = text
				if m.Origin.Kind != protocol.RecordOriginUnknown {
					m.Origin.Projection = protocol.RecordProjectionTruncated
				}
				retained = append(retained, m)
			}
			break
		}
		retained = append(retained, m)
		tokens -= cost
	}
	slices.Reverse(retained)
	return retained
}

func (c *Context) serializedSize(toolResultImages bool) (int, error) {
	records, err := c.ProjectRecords(0, toolResultImages)
	if err != nil {
		return 0, err
	}
	size := 2 + max(0, len(records)-1) // JSON brackets and separators.
	for _, raw := range records {
		size += len(raw)
	}
	return size, nil
}

func (c *Context) PrepareCompaction(config *samplerconfig.ChatCompaction, toolResultImages bool) (*CompactionPlan, error) {
	if err := c.CheckSettled(); err != nil {
		return nil, err
	}
	tokens := int(config.GetKeepRecentTokens())
	if !c.CanCompact(tokens) {
		return nil, rejectCompaction("no newly compactable messages")
	}
	size, err := c.serializedSize(toolResultImages)
	if err != nil {
		return nil, err
	}
	return &CompactionPlan{originalSize: size, users: c.recentUsers(tokens), config: config, toolResultImages: toolResultImages}, nil
}

func (p *CompactionPlan) Apply(records []json.RawMessage, audit Audit, intentID string) (*Context, error) {
	var summary message
	if audit.FinishReason != FinishStop || len(records) != 1 || json.Unmarshal(records[0], &summary) != nil ||
		summary.Role != RoleAssistant || len(summary.ToolCalls) != 0 || strings.TrimSpace(summary.Content) == "" {
		return nil, rejectCompaction("expected one complete text summary")
	}
	handoff, err := replacementMessage(p.config, strings.TrimSpace(summary.Content))
	if err != nil {
		return nil, rejectCompaction(err.Error())
	}
	handoff.Origin = protocol.RecordOrigin{Kind: protocol.RecordOriginCompaction, SourceID: intentID}
	result := &Context{messages: append(slices.Clone(p.users), handoff)}
	if err := p.CheckReduction(result); err != nil {
		return nil, err
	}
	return result, nil
}

// CheckReduction validates the whole replacement after the runtime adds its environment.
func (p *CompactionPlan) CheckReduction(result *Context) error {
	newSize, err := result.serializedSize(p.toolResultImages)
	if err != nil {
		return err
	}
	if newSize >= p.originalSize {
		return rejectCompaction("summary did not reduce serialized model context")
	}
	return nil
}

func rejectCompaction(reason string) error {
	return &protocol.KnownFailureError{Message: "Chat Completions compaction rejected: " + reason, Evidence: &intentrecord.Failure{Reason: reason}}
}
