package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
)

type listPaginationCall struct {
	Offset    int    `json:"offset"`
	Count     int    `json:"count"`
	Type      string `json:"type"`
	NoContent *int   `json:"no_content"`
}

func TestListPaginationCLIAutoAndSinglePage(t *testing.T) {
	tests := []struct {
		command, endpoint string
	}{
		{"asset", "/cgi-bin/material/batchget_material"},
		{"draft", "/cgi-bin/draft/batchget"},
		{"publish", "/cgi-bin/freepublish/batchget"},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			var mu sync.Mutex
			var calls []listPaginationCall
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/cgi-bin/stable_token" {
					universalMux().ServeHTTP(w, r)
					return
				}
				if r.Method != http.MethodPost || r.URL.Path != tt.endpoint {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var call listPaginationCall
				if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				mu.Lock()
				calls = append(calls, call)
				mu.Unlock()
				const total = 7
				n := max(0, min(call.Count, total-call.Offset))
				if call.Offset == 2 {
					n = 2 // The page is short but total_count reports more.
				}
				items := make([]map[string]any, 0, n)
				for i := range n {
					items = append(items, map[string]any{"media_id": fmt.Sprintf("item-%d", call.Offset+i)})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"item": items, "item_count": n, "total_count": total})
			}))
			defer server.Close()
			home := t.TempDir()
			for _, tc := range []struct {
				name      string
				flags     []string
				offsets   []int
				dataCount int
				next      int // -1 = no continuation
				pages     int // 0 = single page
				truncated bool
			}{
				{"single", nil, []int{2}, 2, 4, 0, false},
				{"capped", []string{"--all", "--max-pages", "1"}, []int{2}, 2, 4, 1, true},
				{"all", []string{"--all"}, []int{2, 4}, 5, -1, 2, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					mu.Lock()
					calls = nil
					mu.Unlock()
					args := []string{tt.command, "list", "--offset", "2", "--count", "3"}
					if tt.command == "asset" {
						args = append(args, "--type", "voice")
					} else {
						args = append(args, "--no-content=false")
					}
					r := runCLIAt(home, server.URL, nil, append(args, tc.flags...)...)
					data := decodeOK(t, r)
					if data["offset"] != float64(2) || data["item_count"] != float64(tc.dataCount) || data["total_count"] != float64(7) {
						t.Fatalf("wrong counts or offset: %s", r.Stdout)
					}
					if data["has_more"] != (tc.next >= 0) || (tc.next >= 0 && data["next_offset"] != float64(tc.next)) ||
						(tc.next < 0 && data["next_offset"] != nil) {
						t.Fatalf("wrong continuation: %s", r.Stdout)
					}
					if (tc.truncated && data["truncated"] != true) || (!tc.truncated && data["truncated"] != nil) ||
						(tc.pages > 0 && data["pages"] != float64(tc.pages)) || (tc.pages == 0 && data["pages"] != nil) {
						t.Fatalf("wrong traversal metadata: %s", r.Stdout)
					}
					if !reflect.DeepEqual(data["_untrusted"], []any{"item"}) {
						t.Fatalf("remote item content is not tagged: %s", r.Stdout)
					}
					items := data["item"].([]any)
					if len(items) != tc.dataCount {
						t.Fatalf("item array length does not match item_count: %s", r.Stdout)
					}
					for i, item := range items {
						if item.(map[string]any)["media_id"] != fmt.Sprintf("item-%d", i+2) {
							t.Fatalf("wrong order or short-page advance: %s", r.Stdout)
						}
					}
					mu.Lock()
					defer mu.Unlock()
					var offsets []int
					for _, call := range calls {
						offsets = append(offsets, call.Offset)
						if call.Count != 3 {
							t.Errorf("upstream count = %d, want 3", call.Count)
						}
						if tt.command == "asset" && call.Type != "voice" {
							t.Errorf("upstream type = %q, want voice", call.Type)
						}
						if tt.command != "asset" && (call.NoContent == nil || *call.NoContent != 0) {
							t.Errorf("--no-content=false not propagated: %+v", call)
						}
					}
					if !reflect.DeepEqual(offsets, tc.offsets) {
						t.Errorf("upstream offsets = %v, want %v", offsets, tc.offsets)
					}
				})
			}
		})
	}
}

func TestListPaginationCLIValidationBeforeNetwork(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid pagination arguments should not hit %s", r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	for _, cmd := range []string{"asset", "draft", "publish"} {
		for _, flag := range []struct {
			flag  string
			value string
		}{{"offset", "-1"}, {"count", "0"}, {"count", "21"}, {"max-pages", "0"}, {"max-pages", "101"}, {"max-pages", "1"}} {
			t.Run(cmd+"/"+flag.flag+flag.value, func(t *testing.T) {
				r := runCLIAt(t.TempDir(), server.URL, nil, cmd, "list", "--"+flag.flag+"="+flag.value)
				env := decodeEnvelope(t, r.Stdout)
				if r.ExitCode != 2 || env.OK || env.Error == nil || env.Error.Code != "E_VALIDATION" || env.Error.Retryable {
					t.Fatalf("want non-retryable E_VALIDATION, got %d: %s", r.ExitCode, r.Stdout)
				}
			})
		}
	}
}

func TestListPaginationCLIFailedLaterPageIsNotSuccessfulPartialOutput(t *testing.T) {
	for _, tc := range []struct {
		name, body, code string
	}{
		{"empty_before_reported_total", `{"total_count":3,"item_count":0,"item":[]}`, "E_INTEGRITY"},
		{"malformed_page", `{"total_count":3,"item_count":1,"item":[]}`, "E_INTEGRITY"},
		{"upstream_failure", `{"errcode":48001,"errmsg":"api unauthorized"}`, "E_FORBIDDEN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/cgi-bin/stable_token" {
					universalMux().ServeHTTP(w, r)
					return
				}
				var call listPaginationCall
				if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if call.Offset == 0 {
					_, _ = fmt.Fprint(w, `{"total_count":3,"item_count":1,"item":[{"media_id":"item-0"}]}`)
					return
				}
				if call.Offset != 1 {
					t.Errorf("second request offset = %d, want 1", call.Offset)
				}
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			r := runCLIAt(t.TempDir(), server.URL, nil, "draft", "list", "--all", "--count", "1")
			env := decodeEnvelope(t, r.Stdout)
			if r.ExitCode == 0 || env.OK || env.Error == nil || env.Error.Code != tc.code || len(env.Data) != 0 {
				t.Fatalf("want %s and no partial success payload, got %d: %s", tc.code, r.ExitCode, r.Stdout)
			}
		})
	}
}
