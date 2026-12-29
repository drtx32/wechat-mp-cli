package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

const groupManifest = `[{"title":"supply","author":"A","content":"<p>one</p>","cover_media_id":"COVER1","pic_crop_235_1":"0_0_1_1"},{"title":"noon","author":"A","content":"<p>two</p>","cover_media_id":"COVER2","pic_crop_1_1":"0_0_1_1"}]`

func TestDraftGroupCreate(t *testing.T) {
	for _, scenario := range []string{"verified", "reverse", "missing"} {
		t.Run(scenario, func(t *testing.T) {
			var writes, reads atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/cgi-bin/stable_token":
					universalMux().ServeHTTP(w, r)
				case "/cgi-bin/draft/add":
					writes.Add(1)
					var p struct {
						Articles []map[string]any `json:"articles"`
					}
					if e := json.NewDecoder(r.Body).Decode(&p); e != nil || len(p.Articles) != 2 || p.Articles[0]["title"] != "supply" || p.Articles[1]["title"] != "noon" || p.Articles[0]["thumb_media_id"] != "COVER1" || p.Articles[1]["thumb_media_id"] != "COVER2" {
						t.Errorf("bad grouped payload: %v, %v", p, e)
					}
					universalMux().ServeHTTP(w, r)
				case "/cgi-bin/draft/get":
					reads.Add(1)
					var p map[string]any
					_ = json.NewDecoder(r.Body).Decode(&p)
					if p["media_id"] != "MEDIA_ID" {
						t.Error("wrong readback id")
					}
					switch scenario {
					case "verified":
						_, _ = w.Write([]byte(`{"errcode":0,"news_item":[{"title":"supply","thumb_media_id":"COVER1"},{"title":"noon","thumb_media_id":"COVER2"}]}`))
					case "reverse":
						_, _ = w.Write([]byte(`{"errcode":0,"news_item":[{"title":"noon","thumb_media_id":"COVER2"},{"title":"supply","thumb_media_id":"COVER1"}]}`))
					case "missing":
						_, _ = w.Write([]byte(`{"errcode":40007,"errmsg":"invalid media_id"}`))
					}
				default:
					t.Errorf("unexpected API path %s", r.URL.Path)
					w.WriteHeader(400)
				}
			}))
			defer srv.Close()
			home := t.TempDir()
			base := []string{"draft", "create", "--articles-json", groupManifest, "--dangerous"}
			for _, bad := range [][]string{{"draft", "create", "--articles-json", `[]`, "--dangerous", "--dry-run"}, {"draft", "create", "--articles-json", groupManifest, "--title", "mixed", "--dangerous", "--dry-run"}, {"draft", "create", "--articles-json", `[{"title":"a","content":"<p>x</p>","cover_media_id":"C"},{"title":"b","content":"<p>y</p>","cover_media_id":"C","cover_file":"/tmp/a"}]`, "--dangerous", "--dry-run"}} {
				if r := runCLIAt(home, srv.URL, nil, bad...); r.ExitCode == 0 {
					t.Fatal("bad group accepted")
				}
			}
			dry := decodeOK(t, runCLIAt(home, srv.URL, nil, append(append([]string{}, base...), "--dry-run")...))
			token, _ := dry["confirm_token"].(string)
			if token == "" || writes.Load() != 0 || reads.Load() != 0 {
				t.Fatal("preview wrote or read")
			}
			modified := append([]string{}, base...)
			modified[3] = `[{"title":"supplychanged","content":"<p>one</p>","cover_media_id":"COVER1"},{"title":"noon","content":"<p>two</p>","cover_media_id":"COVER2"}]`
			if r := runCLIAt(home, srv.URL, nil, append(modified, "--confirm", token)...); r.ExitCode == 0 || writes.Load() != 0 {
				t.Fatal("changed payload accepted")
			}
			dry = decodeOK(t, runCLIAt(home, srv.URL, nil, append(append([]string{}, base...), "--dry-run")...))
			token, _ = dry["confirm_token"].(string)
			r := runCLIAt(home, srv.URL, nil, append(base, "--confirm", token)...)
			if scenario == "verified" {
				d := decodeOK(t, r)
				if d["readback_status"] != "verified" {
					t.Fatal(d)
				}
			} else if r.ExitCode == 0 {
				t.Fatal("unverified acknowledged")
			}
			if writes.Load() != 1 || reads.Load() != 1 {
				t.Fatalf("expected one add and one read: %d,%d", writes.Load(), reads.Load())
			}
		})
	}
}
