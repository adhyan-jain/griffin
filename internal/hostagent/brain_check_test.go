package hostagent

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

type mockFileInfo struct {
	name    string
	isDir   bool
	mode    os.FileMode
	size    int64
	modTime time.Time
}

func (m mockFileInfo) Name() string       { return m.name }
func (m mockFileInfo) Size() int64        { return m.size }
func (m mockFileInfo) Mode() os.FileMode  { return m.mode }
func (m mockFileInfo) ModTime() time.Time { return m.modTime }
func (m mockFileInfo) IsDir() bool        { return m.isDir }
func (m mockFileInfo) Sys() any           { return nil }

func TestJJBrainCheckTable(t *testing.T) {
	ctx := context.Background()

	validConfigJSON := []byte(`{"mcpServers":{"griffin":{"command":"/path/griffin-mcp"}}}`)
	unregisteredConfigJSON := []byte(`{"mcpServers":{"other":{"command":"echo"}}}`)

	tests := []struct {
		name        string
		lookupPath  func(string) (string, error)
		statFile    func(string) (os.FileInfo, error)
		readFile    func(string) ([]byte, error)
		listCmd     func(context.Context, string) ([]byte, error)
		wantSuccess bool
		wantErrSub  string
	}{
		{
			name: "agy missing on PATH",
			lookupPath: func(s string) (string, error) {
				return "", errors.New("executable file not found in $PATH")
			},
			statFile: func(s string) (os.FileInfo, error) {
				return mockFileInfo{name: "griffin-mcp", mode: 0o755}, nil
			},
			readFile: func(s string) ([]byte, error) {
				return validConfigJSON, nil
			},
			wantSuccess: false,
			wantErrSub:  "agy binary",
		},
		{
			name: "griffin-mcp binary missing",
			lookupPath: func(s string) (string, error) {
				return "/usr/bin/agy", nil
			},
			statFile: func(s string) (os.FileInfo, error) {
				return nil, os.ErrNotExist
			},
			readFile: func(s string) ([]byte, error) {
				return validConfigJSON, nil
			},
			wantSuccess: false,
			wantErrSub:  "griffin-mcp not installed",
		},
		{
			name: "griffin-mcp is a directory",
			lookupPath: func(s string) (string, error) {
				return "/usr/bin/agy", nil
			},
			statFile: func(s string) (os.FileInfo, error) {
				return mockFileInfo{name: "griffin-mcp", isDir: true, mode: 0o755}, nil
			},
			readFile: func(s string) ([]byte, error) {
				return validConfigJSON, nil
			},
			wantSuccess: false,
			wantErrSub:  "is a directory",
		},
		{
			name: "griffin-mcp is not executable",
			lookupPath: func(s string) (string, error) {
				return "/usr/bin/agy", nil
			},
			statFile: func(s string) (os.FileInfo, error) {
				return mockFileInfo{name: "griffin-mcp", mode: 0o644}, nil
			},
			readFile: func(s string) ([]byte, error) {
				return validConfigJSON, nil
			},
			wantSuccess: false,
			wantErrSub:  "not executable",
		},
		{
			name: "mcp server not registered in config or list",
			lookupPath: func(s string) (string, error) {
				return "/usr/bin/agy", nil
			},
			statFile: func(s string) (os.FileInfo, error) {
				return mockFileInfo{name: "griffin-mcp", mode: 0o755}, nil
			},
			readFile: func(s string) ([]byte, error) {
				return unregisteredConfigJSON, nil
			},
			listCmd: func(ctx context.Context, bin string) ([]byte, error) {
				return []byte("NAME TYPE STATUS COMMAND\nother stdio enabled echo\n"), nil
			},
			wantSuccess: false,
			wantErrSub:  "not registered",
		},
		{
			name: "all prerequisites met via config file",
			lookupPath: func(s string) (string, error) {
				return "/usr/bin/agy", nil
			},
			statFile: func(s string) (os.FileInfo, error) {
				return mockFileInfo{name: "griffin-mcp", mode: 0o755}, nil
			},
			readFile: func(s string) ([]byte, error) {
				return validConfigJSON, nil
			},
			wantSuccess: true,
		},
		{
			name: "all prerequisites met via agy mcp list fallback",
			lookupPath: func(s string) (string, error) {
				return "/usr/bin/agy", nil
			},
			statFile: func(s string) (os.FileInfo, error) {
				return mockFileInfo{name: "griffin-mcp", mode: 0o755}, nil
			},
			readFile: func(s string) ([]byte, error) {
				return nil, os.ErrNotExist
			},
			listCmd: func(ctx context.Context, bin string) ([]byte, error) {
				return []byte("NAME    TYPE   STATUS   COMMAND/URL\ngriffin stdio  enabled  /path/griffin-mcp\n"), nil
			},
			wantSuccess: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checker := JJBrainCheck{
				AgyBinary:   "agy",
				McpBinary:   "/custom/griffin-mcp",
				McpConfig:   "/custom/mcp_config.json",
				LookupPath:  tt.lookupPath,
				StatFile:    tt.statFile,
				ReadFile:    tt.readFile,
				ListCommand: tt.listCmd,
			}

			ok, err := checker.Check(ctx)
			if tt.wantSuccess {
				if !ok || err != nil {
					t.Fatalf("expected success, got ok=%v, err=%v", ok, err)
				}
			} else {
				if ok || err == nil {
					t.Fatalf("expected error, got ok=%v, err=%v", ok, err)
				}
				if tt.wantErrSub != "" && !contains(err.Error(), tt.wantErrSub) {
					t.Errorf("expected error containing %q, got %q", tt.wantErrSub, err.Error())
				}
			}
		})
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || (len(sub) > 0 && indexOf(s, sub) >= 0))
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
