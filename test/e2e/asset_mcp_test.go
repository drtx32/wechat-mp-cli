package e2e

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestAssetMCPImage(t *testing.T) {
	for _, typ := range []string{"image/png", "audio/mpeg", "application/octet-stream"} {
		t.Run(typ, func(t *testing.T) {
			data, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/cgi-bin/stable_token" {
					w.Header().Set("Content-Type", "application/json")
					w.Write([]byte(pathOverrides[r.URL.Path]))
					return
				}
				w.Header().Set("Content-Type", typ)
				w.Write(data)
			}))
			defer srv.Close()
			env := map[string]string{"WECHAT_MP_CLI_API_BASE": srv.URL}
			args := []string{"asset", "get", "--media-id", "MEDIA_ID"}
			run := func(extra ...string) cmdResult {
				return runCLI(t.TempDir(), env, append(append([]string{}, args...), extra...)...)
			}
			ordinary := run()
			if ordinary.ExitCode == 0 || decodeEnvelope(t, ordinary.Stdout).Error == nil {
				t.Fatal("default binary download must require output")
			}
			native := run("--mcp-image")
			if typ == "image/png" {
				var v struct {
					IsMcpEnvelope bool
					Result        struct {
						Content []struct{ Type, MimeType, Data string }
					}
				}
				if native.ExitCode != 0 || json.Unmarshal([]byte(native.Stdout), &v) != nil || !v.IsMcpEnvelope || len(v.Result.Content) != 1 || v.Result.Content[0].Type != "image" || v.Result.Content[0].MimeType != typ || v.Result.Content[0].Data != base64.StdEncoding.EncodeToString(data) {
					t.Fatalf("bad MCP output: %+v", native)
				}
			} else if native.ExitCode == 0 || decodeEnvelope(t, native.Stdout).Error == nil {
				t.Fatal("non-image must require output")
			}
			path := filepath.Join(t.TempDir(), "media.bin")
			saved := run("--output", path)
			if saved.ExitCode != 0 || !decodeEnvelope(t, saved.Stdout).OK {
				t.Fatalf("save failed: %+v", saved)
			}
			b, e := os.ReadFile(path)
			if e != nil || string(b) != string(data) {
				t.Fatal("saved bytes mismatch")
			}
		})
	}
}
