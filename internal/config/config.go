// Package config manages configuration for the cloma CLI.
package config

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/viper"
)

// Default configuration values.
const (
	// DefaultModel is the default AI model to use.
	DefaultModel = "glm-5:cloud"

	// DefaultAgent is the default code agent to run inside the sandbox.
	// Supported values: "claude" (Claude Code), "grok" (Grok Build), "kimi"
	// (Kimi Code), "openclaw" (OpenClaw), "junie" (Junie CLI), "pi"
	// (Pi coding agent) and "dsh" (DeepSeek Harness).
	DefaultAgent = "claude"

	// DefaultOllamaPort is the default port for Ollama.
	DefaultOllamaPort = 11434

	// DefaultOllamaURL is the default URL for Ollama.
	DefaultOllamaURL = "http://localhost:11434"

	// DefaultTemplateTag is the default warm base-image tag. It is the image
	// the sandbox is created from, not a user template layer (see the
	// "template" config key for that).
	DefaultTemplateTag = "claude-code-sandbox-template:warm"

	// StateDirName is the name of the state directory in the user's home.
	StateDirName = ".cloma"

	// WorkspacesDirName is the name of the workspaces subdirectory.
	WorkspacesDirName = "workspaces"
)

// Config holds all configuration values for cloma.
type Config struct {
	// Model is the AI model to use.
	Model string

	// Agent is the code agent to run inside the sandbox ("claude", "grok",
	// "kimi", "openclaw", "junie", "pi" or "dsh").
	Agent string

	// OllamaPort is the port where Ollama is running.
	OllamaPort int

	// OllamaURL is the URL where Ollama is accessible.
	OllamaURL string

	// TemplateTag is the warm base-image tag the sandbox is created from.
	TemplateTag string

	// Template is the default user template layer (a registry name, a
	// directory, or a .zip). Empty means no template.
	Template string

	// StateDir is the path to the state directory (~/.cloma).
	StateDir string

	// WorkspacesDir is the path to the workspaces directory.
	WorkspacesDir string
}

// Initialize sets up default configuration values and environment variable bindings.
// This should be called during application initialization.
func Initialize() error {
	// Set default values
	viper.SetDefault("model", DefaultModel)
	viper.SetDefault("agent", DefaultAgent)
	viper.SetDefault("ollama_port", DefaultOllamaPort)
	viper.SetDefault("ollama_url", DefaultOllamaURL)
	viper.SetDefault("template_tag", DefaultTemplateTag)
	viper.SetDefault("template", "")

	// Bind environment variables
	viper.SetEnvPrefix("CLOMA")
	viper.BindEnv("model", "CLOMA_MODEL")
	viper.BindEnv("agent", "CLOMA_AGENT")

	// Also support OLLAMA_PORT and OLLAMA_URL directly
	viper.BindEnv("ollama_port", "OLLAMA_PORT")
	viper.BindEnv("ollama_url", "OLLAMA_URL")
	// CLOMA_BASE_IMAGE is the new name for the warm base image; keep
	// CLOMA_TEMPLATE_TAG working for existing installs.
	viper.BindEnv("template_tag", "CLOMA_BASE_IMAGE", "CLOMA_TEMPLATE_TAG")
	viper.BindEnv("template", "CLOMA_TEMPLATE")

	// Get home directory for state paths
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("failed to get user home directory: %w", err)
	}

	stateDir := filepath.Join(home, StateDirName)
	workspacesDir := filepath.Join(stateDir, WorkspacesDirName)

	viper.SetDefault("state_dir", stateDir)
	viper.SetDefault("workspaces_dir", workspacesDir)

	// Bind state directories to environment variables
	viper.BindEnv("state_dir", "CLOMA_STATE_DIR")
	viper.BindEnv("workspaces_dir", "CLOMA_WORKSPACES_DIR")

	return nil
}

// Get returns the current configuration as a Config struct.
func Get() *Config {
	return &Config{
		Model:         viper.GetString("model"),
		Agent:         viper.GetString("agent"),
		OllamaPort:    viper.GetInt("ollama_port"),
		OllamaURL:     viper.GetString("ollama_url"),
		TemplateTag:   viper.GetString("template_tag"),
		Template:      viper.GetString("template"),
		StateDir:      viper.GetString("state_dir"),
		WorkspacesDir: viper.GetString("workspaces_dir"),
	}
}

// GetStateDir returns the path to the state directory (~/.cloma).
func GetStateDir() string {
	return viper.GetString("state_dir")
}

// GetWorkspacesDir returns the path to the workspaces directory.
func GetWorkspacesDir() string {
	return viper.GetString("workspaces_dir")
}

// EnsureStateDir creates the state directory if it doesn't exist.
func EnsureStateDir() error {
	stateDir := GetStateDir()
	if err := os.MkdirAll(stateDir, 0755); err != nil {
		return fmt.Errorf("failed to create state directory %s: %w", stateDir, err)
	}
	return nil
}

// EnsureWorkspacesDir creates the workspaces directory if it doesn't exist.
func EnsureWorkspacesDir() error {
	workspacesDir := GetWorkspacesDir()
	if err := os.MkdirAll(workspacesDir, 0755); err != nil {
		return fmt.Errorf("failed to create workspaces directory %s: %w", workspacesDir, err)
	}
	return nil
}

// EnsureAllDirs creates both state and workspaces directories if they don't exist.
func EnsureAllDirs() error {
	if err := EnsureStateDir(); err != nil {
		return err
	}
	if err := EnsureWorkspacesDir(); err != nil {
		return err
	}
	return nil
}

// GetModel returns the configured model.
func GetModel() string {
	return viper.GetString("model")
}

// GetAgent returns the configured code agent ("claude", "grok", "kimi",
// "openclaw", "junie", "pi" or "dsh").
func GetAgent() string {
	return viper.GetString("agent")
}

// GetOllamaPort returns the configured Ollama port.
func GetOllamaPort() int {
	return viper.GetInt("ollama_port")
}

// GetOllamaURL returns the configured Ollama URL.
func GetOllamaURL() string {
	return viper.GetString("ollama_url")
}

// GetTemplateTag returns the configured warm base-image tag.
func GetTemplateTag() string {
	return viper.GetString("template_tag")
}

// GetTemplate returns the configured default user template layer.
func GetTemplate() string {
	return viper.GetString("template")
}
