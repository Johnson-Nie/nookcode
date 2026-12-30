package mcp_test

import (
	"strings"
	"testing"

	"nook/internal/mcp"
)

func TestServerConfigResolveTransport(t *testing.T) {
	tests := []struct {
		name    string
		cfg     mcp.ServerConfig
		want    string
		wantErr string
	}{
		{
			name: "inferred stdio",
			cfg:  mcp.ServerConfig{Command: "npx"},
			want: "stdio",
		},
		{
			name: "inferred http",
			cfg:  mcp.ServerConfig{URL: "https://example.com/mcp"},
			want: "http",
		},
		{
			name:    "neither command nor url",
			cfg:     mcp.ServerConfig{},
			wantErr: "must specify either command (stdio) or url (http)",
		},
		{
			name: "explicit stdio",
			cfg:  mcp.ServerConfig{Type: "stdio", Command: "npx"},
			want: "stdio",
		},
		{
			name: "explicit stdio case-insensitive",
			cfg:  mcp.ServerConfig{Type: " STDIO ", Command: "npx"},
			want: "stdio",
		},
		{
			name:    "stdio missing command",
			cfg:     mcp.ServerConfig{Type: "stdio"},
			wantErr: "requires command",
		},
		{
			name:    "stdio with url conflict",
			cfg:     mcp.ServerConfig{Type: "stdio", Command: "npx", URL: "https://example.com/mcp"},
			wantErr: "cannot be combined with url",
		},
		{
			name: "explicit http",
			cfg:  mcp.ServerConfig{Type: "http", URL: "https://example.com/mcp"},
			want: "http",
		},
		{
			name: "explicit streamable-http",
			cfg:  mcp.ServerConfig{Type: "Streamable-HTTP", URL: "https://example.com/mcp"},
			want: "http",
		},
		{
			name:    "http missing url",
			cfg:     mcp.ServerConfig{Type: "http"},
			wantErr: "requires url",
		},
		{
			name:    "http with command conflict",
			cfg:     mcp.ServerConfig{Type: "streamable-http", Command: "npx", URL: "https://example.com/mcp"},
			wantErr: "cannot be combined with command",
		},
		{
			name:    "sse explicitly rejected",
			cfg:     mcp.ServerConfig{Type: "sse", URL: "https://example.com/sse"},
			wantErr: "not supported",
		},
		{
			name:    "unknown type rejected",
			cfg:     mcp.ServerConfig{Type: "websocket", URL: "wss://example.com"},
			wantErr: "unsupported type",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.cfg.ResolveTransport()
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("ResolveTransport() error = nil, want containing %q", tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ResolveTransport() error = %q, want containing %q", err.Error(), tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveTransport() unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("ResolveTransport() = %q, want %q", got, tc.want)
			}
		})
	}
}
