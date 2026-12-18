package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
)

func TestDraftCoverCropCLIPayloadAndConfirmation(t *testing.T) {
	for _, op := range []string{"create", "update"} {
		t.Run(op, func(t *testing.T) {
			var writes atomic.Int32
			want := []any{
				map[string]any{"ratio": "2.35_1", "x1": "0", "y1": "0", "x2": "0.701493", "y2": "1"},
				map[string]any{"ratio": "1_1", "x1": "0.701493", "y1": "0", "x2": "1", "y2": "1"},
			}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/cgi-bin/stable_token" {
					universalMux().ServeHTTP(w, r)
					return
				}
				route := "add"
				if op == "update" {
					route = "update"
				}
				if r.URL.Path != "/cgi-bin/draft/"+route {
					t.Errorf("unexpected API path %s", r.URL.Path)
					w.WriteHeader(400)
					return
				}
				writes.Add(1)
				var body struct {
					Articles json.RawMessage `json:"articles"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				var article map[string]any
				if op == "create" {
					var items []map[string]any
					if err := json.Unmarshal(body.Articles, &items); err != nil || len(items) != 1 {
						t.Errorf("bad articles: %s (%v)", body.Articles, err)
						w.WriteHeader(400)
						return
					}
					article = items[0]
				} else if err := json.Unmarshal(body.Articles, &article); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				if !reflect.DeepEqual(article["cover_info"], map[string]any{"crop_percent_list": want}) || article["pic_crop_1_1"] != nil || article["pic_crop_235_1"] != nil {
					t.Errorf("wrong crop payload: %#v", article)
				}
				universalMux().ServeHTTP(w, r)
			})
			srv := httptest.NewServer(handler)
			defer srv.Close()
			home := t.TempDir()
			base := []string{"draft", op, "--title", "T", "--content", "<p>test</p>", "--cover-media-id", "THUMB", "--dangerous"}
			if op == "update" {
				base = append(base, "--media-id", "MEDIA_ID")
			}
			args := func(square string, extra ...string) []string {
				result := append(append([]string{}, base...), "--pic-crop-235-1", "0_0_0.701493_1", "--pic-crop-1-1", square)
				return append(result, extra...)
			}
			dry := decodeOK(t, runCLIAt(home, srv.URL, nil, args("0.701493_0_1_1", "--dry-run")...))
			token, _ := dry["confirm_token"].(string)
			if token == "" || writes.Load() != 0 {
				t.Fatalf("dry-run wrote or lacked token: %v", dry)
			}
			wrong := runCLIAt(home, srv.URL, nil, args("0.7_0_1_1", "--confirm", token)...)
			if wrong.ExitCode == 0 || writes.Load() != 0 {
				t.Fatalf("changed crop accepted: %v", wrong)
			}
			dry = decodeOK(t, runCLIAt(home, srv.URL, nil, args("0.701493_0_1_1", "--dry-run")...))
			token, _ = dry["confirm_token"].(string)
			decodeOK(t, runCLIAt(home, srv.URL, nil, args("0.701493_0_1_1", "--confirm", token)...))
			if n := writes.Load(); n != 1 {
				t.Fatalf("writes = %d; want one simulated write", n)
			}
		})
	}
}
