package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sync/atomic"
	"testing"
)

const mockMP4 = "\x00\x00\x00\x18ftypisom\x00\x00\x00\x00testdata"

func TestAssetUploadPermanentMultipart(t *testing.T) {
	for _, tc := range []struct {
		typ, name, mime, data string
		flags                 []string
		description           map[string]string
	}{
		{typ: "voice", name: "clip.MP3", mime: "audio/mpeg", data: "ID3\x00mock"},
		{typ: "voice", name: "clip.wma", mime: "audio/x-ms-wma", data: "\x30\x26\xb2\x75\x8e\x66\xcf\x11\xa6\xd9\x00\xaa\x00\x62\xce\x6c"},
		{typ: "voice", name: "clip.wav", mime: "audio/wav", data: "RIFF\x00\x00\x00\x00WAVE"},
		{typ: "voice", name: "clip.amr", mime: "audio/amr", data: "#!AMR\nmock"},
		{typ: "thumb", name: "cover.jpg", mime: "image/jpeg", data: "\xff\xd8\xffmock"},
		{typ: "video", name: "clip.mp4", mime: "video/mp4", data: mockMP4,
			flags:       []string{"--title", "A title", "--introduction", "简介"},
			description: map[string]string{"title": "A title", "introduction": "简介"}},
		{typ: "video", name: "no-description.mp4", mime: "video/mp4", data: mockMP4,
			description: map[string]string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requestCount atomic.Int32
			var uploadCount atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requestCount.Add(1)
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/cgi-bin/stable_token":
					_, _ = io.WriteString(w, `{"access_token":"mock-token","expires_in":7200}`)
				case "/cgi-bin/material/add_material":
					uploadCount.Add(1)
					if r.Method != http.MethodPost || r.URL.Query().Get("type") != tc.typ ||
						r.URL.Query().Get("access_token") != "mock-token" {
						t.Errorf("unexpected upload method or query: %s %s", r.Method, r.URL.RawQuery)
					}
					if err := r.ParseMultipartForm(1 << 20); err != nil {
						t.Errorf("parse multipart upload: %v", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					defer func() { _ = r.MultipartForm.RemoveAll() }()
					file, hdr, err := r.FormFile("media")
					if err != nil {
						t.Errorf("missing media part: %v", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					defer func() { _ = file.Close() }()
					data, err := io.ReadAll(file)
					if err != nil || !bytes.Equal(data, []byte(tc.data)) || hdr.Filename != tc.name ||
						hdr.Header.Get("Content-Type") != tc.mime {
						t.Errorf("bad media part: %q %q, read error %v", hdr.Filename, hdr.Header.Get("Content-Type"), err)
					}
					description := r.MultipartForm.Value["description"]
					if tc.description == nil {
						if len(description) != 0 {
							t.Errorf("non-video has description: %v", description)
						}
					} else if len(description) != 1 {
						t.Errorf("video needs 1 description part, got %v", description)
					} else {
						var got map[string]string
						if err := json.Unmarshal([]byte(description[0]), &got); err != nil || !reflect.DeepEqual(got, tc.description) {
							t.Errorf("video description = %v, want %v; parse error %v", got, tc.description, err)
						}
					}
					_, _ = io.WriteString(w, `{"media_id":"mock-upload"}`)
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			home := t.TempDir()
			path := writeFile(t, home, tc.name, tc.data)
			args := append([]string{"asset", "upload", path, "--type", tc.typ}, tc.flags...)
			missing := runCLIAt(home, srv.URL, nil, args...)
			if env := decodeEnvelope(t, missing.Stdout); env.OK || env.Error == nil || env.Error.Code != "E_CONFIRMATION_REQUIRED" {
				t.Fatalf("unconfirmed upload should fail: %s", missing.Stdout)
			}
			preview := decodeOK(t, runCLIAt(home, srv.URL, nil, append(args, "--dry-run")...))
			token := preview["confirm_token"].(string)
			if requestCount.Load() != 0 {
				t.Fatal("dry-run contacted the mock upstream")
			}
			if err := os.WriteFile(path, []byte(tc.data+"modified"), 0o600); err != nil {
				t.Fatal(err)
			}
			confirm := append(args, "--confirm", token)
			changed := runCLIAt(home, srv.URL, nil, confirm...)
			if env := decodeEnvelope(t, changed.Stdout); env.OK || env.Error == nil || requestCount.Load() != 0 {
				t.Fatalf("changed file must not be uploaded: %s", changed.Stdout)
			}
			if err := os.WriteFile(path, []byte(tc.data), 0o600); err != nil {
				t.Fatal(err)
			}
			differentAccount := runCLIAt(home, srv.URL, map[string]string{"WECHAT_MP_CLI_APP_ID": "different-test-app"}, confirm...)
			if env := decodeEnvelope(t, differentAccount.Stdout); env.OK || env.Error == nil || requestCount.Load() != 0 {
				t.Fatalf("changed account must not be uploaded to: %s", differentAccount.Stdout)
			}
			result := decodeOK(t, runCLIAt(home, srv.URL, nil, confirm...))
			if result["media_id"] != "mock-upload" || result["type"] != tc.typ || uploadCount.Load() != 1 {
				t.Fatalf("upload outcome = %v, count = %d", result, uploadCount.Load())
			}
			replay := runCLIAt(home, srv.URL, nil, confirm...)
			if env := decodeEnvelope(t, replay.Stdout); env.OK || env.Error == nil || uploadCount.Load() != 1 {
				t.Fatalf("token replay must not upload twice: %s", replay.Stdout)
			}
		})
	}
}

func TestAssetUploadPermanentPreflightFailures(t *testing.T) {
	home := t.TempDir()
	for _, tc := range []struct {
		name, typ, data string
		flags           []string
	}{
		{name: "wrong.jpg", typ: "thumb", data: "not jpeg"},
		{name: "oversize.jpg", typ: "thumb", data: "\xff\xd8\xff" + string(make([]byte, 64<<10))},
		{name: "empty.mp4", typ: "video"},
		{name: "wrong.mp4", typ: "video", data: "plain text"},
		{name: "unexpected-title.mp3", typ: "voice", data: "ID3mock", flags: []string{"--title", "not for voice"}},
		{name: "use-existing.jpg", typ: "image", data: "\xff\xd8\xff"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFile(t, home, tc.name, tc.data)
			args := append([]string{"asset", "upload", path, "--type", tc.typ, "--dry-run"}, tc.flags...)
			r := runCLI(home, nil, args...)
			env := decodeEnvelope(t, r.Stdout)
			if env.OK || env.Error == nil || env.Error.Code != "E_VALIDATION" || r.ExitCode != 2 {
				t.Fatalf("want validation error, exit=%d response=%s", r.ExitCode, r.Stdout)
			}
		})
	}
}

func TestAssetUploadPermanentUpstreamFailures(t *testing.T) {
	for _, tc := range []struct{ body, code string }{
		{`{"errcode":48001,"errmsg":"api unauthorized"}`, "E_FORBIDDEN"},
		{`{"errcode":0}`, "E_INTEGRITY"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/cgi-bin/stable_token" {
					_, _ = io.WriteString(w, `{"access_token":"mock-token","expires_in":7200}`)
					return
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			home := t.TempDir()
			path := writeFile(t, home, "cover.jpg", "\xff\xd8\xffmock")
			args := []string{"asset", "upload", path, "--type", "thumb"}
			preview := decodeOK(t, runCLIAt(home, srv.URL, nil, append(args, "--dry-run")...))
			r := runCLIAt(home, srv.URL, nil, append(args, "--confirm", preview["confirm_token"].(string))...)
			env := decodeEnvelope(t, r.Stdout)
			if env.OK || env.Error == nil || env.Error.Code != tc.code || env.Error.Retryable {
				t.Fatalf("want nonretryable %s, exit=%d response=%s", tc.code, r.ExitCode, r.Stdout)
			}
		})
	}
}
