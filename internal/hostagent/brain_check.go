package hostagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// JJBrainCheck tests whether the host or worker environment satisfies all prerequisites for jj_brain:
// 1. agy is on PATH
// 2. griffin-mcp executable is installed
// 3. griffin MCP server is registered with agy
type JJBrainCheck struct {
	AgyBinary   string
	McpBinary   string
	McpConfig   string
	LookupPath  func(file string) (string, error)
	StatFile    func(name string) (os.FileInfo, error)
	ReadFile    func(name string) ([]byte, error)
	ListCommand func(ctx context.Context, binary string) ([]byte, error)
}

// DefaultJJBrainCheck constructs a JJBrainCheck using environment variables and default paths.
func DefaultJJBrainCheck() JJBrainCheck {
	agyBin := os.Getenv("AGY_BINARY")
	if agyBin == "" {
		agyBin = "agy"
	}

	mcpBin := os.Getenv("GRIFFIN_MCP_PATH")
	if mcpBin == "" {
		mcpBin = resolveDefaultMcpPath()
	}

	mcpCfg := os.Getenv("AGY_MCP_CONFIG")

	return JJBrainCheck{
		AgyBinary: agyBin,
		McpBinary: mcpBin,
		McpConfig: mcpCfg,
	}
}

func resolveDefaultMcpPath() string {
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".griffin-host", "griffin-mcp")
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	if info, err := os.Stat("/opt/griffin/griffin-mcp"); err == nil && !info.IsDir() {
		return "/opt/griffin/griffin-mcp"
	}
	if lp, err := exec.LookPath("griffin-mcp"); err == nil {
		return lp
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".griffin-host", "griffin-mcp")
	}
	return "griffin-mcp"
}

// Check evaluates all three prerequisites. It returns true only if all 3 pass.
func (c JJBrainCheck) Check(ctx context.Context) (bool, error) {
	// 1. Verify agy binary on PATH
	lookup := c.LookupPath
	if lookup == nil {
		lookup = exec.LookPath
	}
	if _, err := lookup(c.AgyBinary); err != nil {
		return false, fmt.Errorf("agy binary %q not found on PATH: %w", c.AgyBinary, err)
	}

	// 2. Verify griffin-mcp executable is installed
	stat := c.StatFile
	if stat == nil {
		stat = os.Stat
	}
	mcpPath := c.McpBinary
	if mcpPath == "" {
		mcpPath = resolveDefaultMcpPath()
	}
	info, err := stat(mcpPath)
	if err != nil {
		return false, fmt.Errorf("griffin-mcp not installed at %q: %w", mcpPath, err)
	}
	if info.IsDir() {
		return false, fmt.Errorf("griffin-mcp at %q is a directory, expected executable file", mcpPath)
	}
	// Check executable bit (at least user, group, or other execute bit set)
	if info.Mode()&0o111 == 0 {
		return false, fmt.Errorf("griffin-mcp at %q is not executable (mode %v)", mcpPath, info.Mode())
	}

	// 3. Verify MCP server is registered with agy
	readFile := c.ReadFile
	if readFile == nil {
		readFile = os.ReadFile
	}

	candidateConfigs := []string{}
	if c.McpConfig != "" {
		candidateConfigs = append(candidateConfigs, c.McpConfig)
	} else if home, err := os.UserHomeDir(); err == nil {
		candidateConfigs = append(candidateConfigs,
			filepath.Join(home, ".gemini", "config", "mcp_config.json"),
			filepath.Join(home, ".gemini", "antigravity", "mcp_config.json"),
			filepath.Join(home, ".config", "agy", "mcp_config.json"),
		)
	}

	registered := false
	for _, cfgPath := range candidateConfigs {
		data, err := readFile(cfgPath)
		if err != nil {
			continue
		}
		var parsed struct {
			McpServers map[string]any `json:"mcpServers"`
		}
		if err := json.Unmarshal(data, &parsed); err == nil && parsed.McpServers != nil {
			if _, exists := parsed.McpServers["griffin"]; exists {
				registered = true
				break
			}
		}
	}

	if !registered {
		// Fallback: query `agy mcp list`
		listCmd := c.ListCommand
		if listCmd == nil {
			listCmd = func(cmdCtx context.Context, bin string) ([]byte, error) {
				timeoutCtx, cancel := context.WithTimeout(cmdCtx, 3*time.Second)
				defer cancel()
				return exec.CommandContext(timeoutCtx, bin, "mcp", "list").CombinedOutput()
			}
		}
		out, err := listCmd(ctx, c.AgyBinary)
		if err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				fields := strings.Fields(line)
				if len(fields) > 0 && fields[0] == "griffin" {
					registered = true
					break
				}
			}
		}
	}

	if !registered {
		return false, errors.New("mcp server \"griffin\" is not registered with agy")
	}

	return true, nil
}

// IsJJBrainSupported reports whether the environment supports jj_brain.
func IsJJBrainSupported() bool {
	check := DefaultJJBrainCheck()
	ok, _ := check.Check(context.Background())
	return ok
}
