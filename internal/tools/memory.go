package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/axispx/zeta/internal/memory"
)

// Memory is the tool name for automatic per-project memory.
const Memory = "memory"

type memoryTool struct {
	store     *memory.Store
	sessionID string
}

func (memoryTool) Name() string { return Memory }

func (memoryTool) Description() string {
	return "Manage durable per-project memory stored under ~/.zeta/memory/ for this project. " +
		"Save user preferences, workflow corrections/feedback, ongoing project context, or external references so future sessions remember them. " +
		"Never save code architecture, file layouts, git history, fixed-bug details, ephemeral task state (use todo), secrets, or anything already in AGENTS.md. " +
		"Actions: save (create or replace a topic file; the MEMORY.md index updates automatically), " +
		"read (load a topic file), delete (remove a stale or wrong file), list (show the current index)."
}

func (memoryTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        []string{"save", "read", "delete", "list"},
				"description": "Operation to perform.",
			},
			"file": map[string]any{
				"type":        "string",
				"description": "Topic filename slug such as feedback_testing.md (.md added if omitted). Required for save, read, and delete. Never MEMORY.md.",
			},
			"type": map[string]any{
				"type":        "string",
				"enum":        []string{"user", "feedback", "project", "reference"},
				"description": "Memory kind (required for save).",
			},
			"name": map[string]any{
				"type":        "string",
				"description": "Short human title (required for save, max 100 chars).",
			},
			"description": map[string]any{
				"type":        "string",
				"description": "One-line index hook so future sessions know when to read this memory (required for save, max 200 chars).",
			},
			"content": map[string]any{
				"type":        "string",
				"description": "Markdown body of the memory (required for save).",
			},
		},
		"required": []string{"action"},
	}
}

type memoryArgs struct {
	Action      string `json:"action"`
	File        string `json:"file"`
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Content     string `json:"content"`
}

func (memoryTool) Summary(raw json.RawMessage) string {
	var a memoryArgs
	_ = json.Unmarshal(raw, &a)
	action := strings.ToLower(strings.TrimSpace(a.Action))
	file := strings.TrimSpace(a.File)
	if norm, err := memory.NormalizeFile(file); err == nil {
		file = norm
	}
	switch action {
	case "save":
		label := strings.Join(strings.Fields(a.Name), " ")
		if label == "" {
			label = strings.Join(strings.Fields(a.Description), " ")
		}
		if file != "" && label != "" {
			return fmt.Sprintf("%s save %s — %s", Memory, file, label)
		}
		if file != "" {
			return fmt.Sprintf("%s save %s", Memory, file)
		}
		return Memory + " save"
	case "read", "delete":
		if file != "" {
			return fmt.Sprintf("%s %s %s", Memory, action, file)
		}
		return Memory + " " + action
	case "list":
		return Memory + " list"
	default:
		return Memory
	}
}

func (t memoryTool) Run(_ context.Context, _ string, raw json.RawMessage) (string, error) {
	if t.store == nil {
		return "", fmt.Errorf("memory store unavailable")
	}
	var a memoryArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(a.Action)) {
	case "save":
		saved, err := t.store.Save(memory.Entry{
			File:        a.File,
			Name:        a.Name,
			Description: a.Description,
			Type:        memory.Kind(a.Type),
			SessionID:   t.sessionID,
			Content:     a.Content,
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Saved %s (%s): %s", saved.File, saved.Type, saved.Name), nil
	case "read":
		entry, err := t.store.Read(a.File)
		if err != nil {
			return "", err
		}
		return memory.FormatEntry(entry), nil
	case "delete":
		name, err := t.store.Delete(a.File)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Deleted %s", name), nil
	case "list":
		idx, err := t.store.Index()
		if err != nil {
			return "", err
		}
		if idx == "" {
			return "No project memories saved yet.", nil
		}
		return idx, nil
	default:
		return "", fmt.Errorf("action must be save, read, delete, or list")
	}
}
