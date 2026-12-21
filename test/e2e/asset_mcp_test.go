package e2e

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestAssetMCPMedia(t *testing.T) {
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	wav := []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x40\x1f\x00\x00\x01\x00\x08\x00data\x00\x00\x00\x00")
	mp3 := append([]byte("ID3\x04\x00\x00\x00\x00\x00\x00\xff\xfb\x90\x64"), make([]byte, 413)...)
	for _, tc := range []struct {
		name, mime, flag, kind, expectedMIME string
		path                                 []string
		body                                 []byte
	}{
		{"permanent image", "image/png", "--mcp-image", "image", "image/png", []string{"asset", "get"}, png},
		{"temporary image", "image/png; charset=binary", "--mcp-image", "image", "image/png", []string{"asset", "temp", "get"}, png},
		{"permanent audio", "audio/x-wav", "--mcp-audio", "audio", "audio/wav", []string{"asset", "get"}, wav},
		{"MPEG audio", "audio/mpeg", "--mcp-audio", "audio", "audio/mpeg", []string{"asset", "get"}, mp3},
		{"ID3 tag without audio", "audio/mpeg", "--mcp-audio", "", "", []string{"asset", "get"}, mp3[:10]},
		{"temporary audio", "audio/amr", "--mcp-audio", "audio", "audio/amr", []string{"asset", "temp", "get"}, []byte("#!AMR\n\x7c")},
		{"HD voice", "audio/wav", "--mcp-audio", "audio", "audio/wav", []string{"asset", "temp", "get-hd-voice"}, wav},
		{"PNG without content type", "", "--mcp-image", "image", "image/png", []string{"asset", "get"}, png},
		{"JPEG without content type", "", "--mcp-image", "image", "image/jpeg", []string{"asset", "get"}, jpg.Bytes()},
		{"non-image without content type", "", "--mcp-image", "", "", []string{"asset", "get"}, wav},
		{"short PNG without content type", "", "--mcp-image", "", "", []string{"asset", "get"}, png[:8]},
		{"audio without content type", "", "--mcp-audio", "", "", []string{"asset", "get"}, wav},
		{"over inline cap without content type", "", "--mcp-image", "", "", []string{"asset", "get"}, append(append([]byte{}, png...), make([]byte, 4<<20)...)},
		{"octet stream", "application/octet-stream", "--mcp-image", "", "", []string{"asset", "get"}, png},
		{"mislabeled image", "image/png", "--mcp-image", "", "", []string{"asset", "get"}, wav},
		{"mislabeled audio", "audio/wav", "--mcp-audio", "", "", []string{"asset", "get"}, png},
		{"video", "video/mp4", "--mcp-audio", "", "", []string{"asset", "get"}, []byte("\x00\x00\x00\x18ftypmp42xxxxmp42")},
		{"proprietary voice", "audio/speex", "--mcp-audio", "", "", []string{"asset", "temp", "get-hd-voice"}, []byte("Speex")},
		{"SVG", "image/svg+xml", "--mcp-image", "", "", []string{"asset", "get"}, []byte("<svg xmlns='http://www.w3.org/2000/svg'/>")},
		{"over inline cap", "image/png", "--mcp-image", "", "", []string{"asset", "get"}, append(append([]byte{}, png...), make([]byte, 4<<20)...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/cgi-bin/stable_token" {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(pathOverrides[r.URL.Path]))
					return
				}
				if tc.mime == "" {
					// Suppress net/http's automatic content-type sniffing so the test exercises no header.
					w.Header()["Content-Type"] = nil
				} else {
					w.Header().Set("Content-Type", tc.mime)
				}
				w.Header().Set("Content-Disposition", `attachment; filename="fixture.bin"`)
				_, _ = w.Write(tc.body)
			}))
			defer srv.Close()
			args := append(append([]string{}, tc.path...), "--media-id", "MEDIA_ID")
			run := func(extra ...string) cmdResult {
				return runCLIAt(t.TempDir(), srv.URL, nil, append(append([]string{}, args...), extra...)...)
			}
			requireValidation := func(result cmdResult) {
				t.Helper()
				env := decodeEnvelope(t, result.Stdout)
				if result.ExitCode != 2 || env.OK || env.Error == nil || env.Error.Code != "E_VALIDATION" {
					t.Fatalf("expected standard validation envelope: %+v", result)
				}
			}
			requireValidation(run())
			native := run(tc.flag, "--compact")
			if tc.kind == "" {
				requireValidation(native)
			} else {
				var v struct {
					IsMcpEnvelope bool
					Result        struct {
						Content           []struct{ Type, MimeType, Data string }
						StructuredContent struct {
							Filename  string
							Untrusted []string `json:"_untrusted"`
						}
					}
				}
				if native.ExitCode != 0 || json.Unmarshal([]byte(native.Stdout), &v) != nil || !v.IsMcpEnvelope || len(v.Result.Content) != 1 {
					t.Fatalf("bad MCP output: %+v", native)
				}
				block := v.Result.Content[0]
				if block.Type != tc.kind || block.MimeType != tc.expectedMIME || block.Data != base64.StdEncoding.EncodeToString(tc.body) ||
					v.Result.StructuredContent.Filename != "fixture.bin" || len(v.Result.StructuredContent.Untrusted) != 1 || v.Result.StructuredContent.Untrusted[0] != "filename" {
					t.Fatalf("invalid content or metadata: %+v", v)
				}
			}
			path := filepath.Join(t.TempDir(), "media.bin")
			saved := run("--output", path)
			if saved.ExitCode != 0 || !decodeEnvelope(t, saved.Stdout).OK {
				t.Fatalf("save failed: %+v", saved)
			}
			b, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(b, tc.body) {
				t.Fatalf("saved bytes mismatch (error: %v)", err)
			}
		})
	}
}

func TestAssetMCPOptionsAndMetadata(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/cgi-bin/stable_token" {
			_, _ = w.Write([]byte(pathOverrides[r.URL.Path]))
			return
		}
		_, _ = w.Write([]byte(`{"video_url":"https://example.invalid/video"}`))
	}))
	defer srv.Close()
	run := func(extra ...string) cmdResult {
		return runCLIAt(t.TempDir(), srv.URL, nil, append([]string{"asset", "get", "--media-id", "MEDIA_ID"}, extra...)...)
	}
	for _, flags := range [][]string{
		{"--mcp-audio", "--mcp-image"}, {"--mcp-audio", "--format", "text"},
		{"--mcp-image", "--output", filepath.Join(t.TempDir(), "unwritten.png")},
	} {
		result := run(flags...)
		if result.ExitCode != 2 {
			t.Fatalf("conflicting flags %v: %+v", flags, result)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("requests made despite incompatible flags")
	}
	if result := run(); result.ExitCode != 0 || !decodeEnvelope(t, result.Stdout).OK {
		t.Fatalf("metadata must retain standard envelope: %+v", result)
	}
	if result := run("--mcp-audio"); result.ExitCode != 2 || decodeEnvelope(t, result.Stdout).Error == nil {
		t.Fatalf("metadata cannot yield native audio: %+v", result)
	}
}
