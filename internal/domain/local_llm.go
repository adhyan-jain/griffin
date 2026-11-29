package domain

import (
	"encoding/json"
	"fmt"
	"strings"
)

// LocalLLMOp identifies the bounded local-GPU operation to run on Ollama.
type LocalLLMOp string

const (
	LocalLLMExtract        LocalLLMOp = "extract"
	LocalLLMFormatJSON     LocalLLMOp = "format_json"
	LocalLLMSpellcheck     LocalLLMOp = "spellcheck"
	LocalLLMSummarizeShort LocalLLMOp = "summarize_short"
)

// LocalLLMAction is the host op payload under task.InputPayload["local_llm"].
type LocalLLMAction struct {
	Op     LocalLLMOp     `json:"op"`
	Input  string         `json:"input"`
	Schema map[string]any `json:"schema,omitempty"`
	Model  string         `json:"model,omitempty"`
}

// ParseLocalLLM extracts a local_llm host op from a task's InputPayload.
func ParseLocalLLM(raw json.RawMessage) (*LocalLLMAction, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var wrap struct {
		LocalLLM *LocalLLMAction `json:"local_llm"`
	}
	if err := json.Unmarshal(raw, &wrap); err != nil || wrap.LocalLLM == nil {
		return nil, nil
	}
	act := wrap.LocalLLM
	switch act.Op {
	case LocalLLMExtract, LocalLLMFormatJSON, LocalLLMSpellcheck, LocalLLMSummarizeShort:
	default:
		return nil, fmt.Errorf("%w: invalid local_llm.op %q", ErrValidation, act.Op)
	}
	if strings.TrimSpace(act.Input) == "" {
		return nil, fmt.Errorf("%w: local_llm.input is required", ErrValidation)
	}
	return act, nil
}

// ValidateJSONAgainstSchema checks that rawJSON is valid JSON and satisfies basic JSON Schema
// (type, required fields, and property types) for format_json validation.
func ValidateJSONAgainstSchema(rawJSON string, schema map[string]any) error {
	var val any
	if err := json.Unmarshal([]byte(strings.TrimSpace(rawJSON)), &val); err != nil {
		return fmt.Errorf("invalid json: %w", err)
	}
	if len(schema) == 0 {
		return nil
	}
	return validateValueAgainstSchema(val, schema)
}

func validateValueAgainstSchema(val any, schema map[string]any) error {
	if expectedType, ok := schema["type"].(string); ok {
		switch expectedType {
		case "object":
			m, ok := val.(map[string]any)
			if !ok {
				return fmt.Errorf("expected object, got %T", val)
			}
			if reqAny, ok := schema["required"].([]any); ok {
				for _, r := range reqAny {
					if key, ok := r.(string); ok {
						if _, exists := m[key]; !exists {
							return fmt.Errorf("missing required field %q", key)
						}
					}
				}
			}
			if reqStrs, ok := schema["required"].([]string); ok {
				for _, key := range reqStrs {
					if _, exists := m[key]; !exists {
						return fmt.Errorf("missing required field %q", key)
					}
				}
			}
			if props, ok := schema["properties"].(map[string]any); ok {
				for k, propRaw := range props {
					if propSchema, ok := propRaw.(map[string]any); ok {
						if child, exists := m[k]; exists && child != nil {
							if err := validateValueAgainstSchema(child, propSchema); err != nil {
								return fmt.Errorf("%s: %w", k, err)
							}
						}
					}
				}
			}
		case "array":
			if _, ok := val.([]any); !ok {
				return fmt.Errorf("expected array, got %T", val)
			}
		case "string":
			if _, ok := val.(string); !ok {
				return fmt.Errorf("expected string, got %T", val)
			}
		case "number", "integer":
			if _, ok := val.(float64); !ok {
				return fmt.Errorf("expected number, got %T", val)
			}
		case "boolean":
			if _, ok := val.(bool); !ok {
				return fmt.Errorf("expected boolean, got %T", val)
			}
		}
	}
	return nil
}
