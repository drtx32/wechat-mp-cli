package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
)

func TestAnalyticsAdditionalEndpointMappings(t *testing.T) {
	const begin = "2026-01-01"
	cases := []struct {
		family, leaf, endpoint, lastDate string
	}{
		{"message", "summary", "getupstreammsg", "2026-01-07"},
		{"message", "hour", "getupstreammsghour", begin},
		{"message", "week", "getupstreammsgweek", begin},
		{"message", "month", "getupstreammsgmonth", begin},
		{"message", "distribution", "getupstreammsgdist", "2026-01-15"},
		{"message", "distribution-week", "getupstreammsgdistweek", "2026-01-15"},
		{"message", "distribution-month", "getupstreammsgdistmonth", "2026-01-15"},
		{"api", "summary", "getinterfacesummary", "2026-01-30"},
		{"api", "summary-hour", "getinterfacesummaryhour", begin},
	}
	for _, tc := range cases {
		t.Run(tc.family+"/"+tc.leaf, func(t *testing.T) {
			var hits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/cgi-bin/stable_token" {
					universalMux().ServeHTTP(w, r)
					return
				}
				hits.Add(1)
				if want := "/datacube/" + tc.endpoint; r.Method != http.MethodPost || r.URL.Path != want || r.URL.Query().Get("access_token") != "test-access-token" {
					t.Errorf("request method=%q path=%q token_matches=%v, want POST %s with mock token", r.Method, r.URL.Path, r.URL.Query().Get("access_token") == "test-access-token", want)
				}
				var body map[string]any
				want := map[string]any{"begin_date": begin, "end_date": tc.lastDate}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !reflect.DeepEqual(body, want) {
					t.Errorf("request payload=%v, error=%v, want %v", body, err, want)
				}
				_, _ = fmt.Fprint(w, `{"list":[{"ref_date":"2026-01-01","msg_count":12}]}`)
			}))
			defer server.Close()
			result := runCLIAt(t.TempDir(), server.URL, nil, "analytics", tc.family, tc.leaf, "--begin-date", begin, "--end-date", tc.lastDate)
			got := decodeOK(t, result)
			if hits.Load() != 1 || got["begin_date"] != begin || got["end_date"] != tc.lastDate ||
				!reflect.DeepEqual(got["list"], []any{map[string]any{"ref_date": begin, "msg_count": float64(12)}}) {
				t.Fatalf("hits=%d unexpected result: %#v", hits.Load(), got)
			}
		})
	}
}

func TestAnalyticsAdditionalValidationBeforeNetwork(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	for _, tc := range []struct{ family, leaf, begin, end string }{
		{"message", "summary", "2026-01-01", "2026-01-08"},
		{"message", "summary", "2099-01-01", "2099-01-01"},
		{"message", "summary", "2026-01-02", "2026-01-01"},
		{"message", "summary", "not-a-date", "2026-01-01"},
		{"message", "summary", "2026-01-1", "2026-01-07"},
		{"message", "hour", "2026-01-01", "2026-01-02"},
		{"message", "week", "2026-01-01", "2026-01-02"},
		{"message", "month", "2026-01-01", "2026-01-02"},
		{"message", "distribution", "2026-01-01", "2026-01-16"},
		{"message", "distribution-week", "2026-01-01", "2026-01-16"},
		{"message", "distribution-month", "2026-01-01", "2026-01-16"},
		{"api", "summary", "2026-01-01", "2026-01-31"},
		{"api", "summary-hour", "2026-01-01", "2026-01-02"},
	} {
		result := runCLIAt(t.TempDir(), server.URL, nil, "analytics", tc.family, tc.leaf, "--begin-date", tc.begin, "--end-date", tc.end)
		expectAnalyticsError(t, result, "E_VALIDATION", 2)
	}
	if hits.Load() != 0 {
		t.Fatalf("invalid inputs made %d network calls", hits.Load())
	}
}

func TestDraftProductCardLookup(t *testing.T) {
	const productID = "123456789012345678901"
	const html = "<aside>untrusted sample</aside>"
	for _, tc := range []struct {
		name   string
		body   string
		key    any
		dom    any
		marker any
	}{
		{"key and DOM", `{"errcode":0,"errmsg":"ok","product_key":"PRODUCT_KEY","DOM":"<aside>untrusted sample</aside>","unexpected":"do not expose"}`, "PRODUCT_KEY", html, []any{"dom"}},
		{"only key", `{"errcode":0,"product_key":"PRODUCT_KEY"}`, "PRODUCT_KEY", nil, nil},
		{"only DOM", `{"errcode":0,"DOM":"<aside>untrusted sample</aside>"}`, nil, html, []any{"dom"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/cgi-bin/stable_token" {
					universalMux().ServeHTTP(w, r)
					return
				}
				hits.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != "/channels/ec/service/product/getcardinfo" || r.URL.Query().Get("access_token") != "test-access-token" {
					t.Errorf("unexpected product card request: method=%s path=%s", r.Method, r.URL.Path)
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil ||
					!reflect.DeepEqual(body, map[string]any{"product_id": productID, "article_type": "news", "card_type": float64(0)}) {
					t.Errorf("bad body: %v (%v)", body, err)
				}
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			got := decodeOK(t, runCLIAt(t.TempDir(), server.URL, nil, "draft", "product-card", "--product-id", productID, "--article-type", "news", "--card-type", "0"))
			if hits.Load() != 1 || got["product_id"] != productID || got["product_key"] != tc.key || got["dom"] != tc.dom ||
				!reflect.DeepEqual(got["_untrusted"], tc.marker) || got["unexpected"] != nil {
				t.Fatalf("hits=%d unexpected card result: %#v", hits.Load(), got)
			}
		})
	}
}

func TestDraftProductCardValidationBeforeNetwork(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	for _, args := range [][]string{
		{"--article-type", "news", "--card-type", "0"},
		{"--product-id", "1", "--article-type", "article", "--card-type", "0"},
		{"--product-id", "1", "--article-type", "newspic"},
		{"--product-id", "1", "--article-type", "newspic", "--card-type", "4"},
		{"--product-id", "1", "--article-type", "newspic", "--card-type", "-1"},
	} {
		result := runCLIAt(t.TempDir(), server.URL, nil, append([]string{"draft", "product-card"}, args...)...)
		expectAnalyticsError(t, result, "E_VALIDATION", 2)
	}
	if hits.Load() != 0 {
		t.Fatalf("invalid product card inputs made %d network calls", hits.Load())
	}
}

func TestAnalyticsAndProductCardPermissionErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cgi-bin/stable_token" {
			universalMux().ServeHTTP(w, r)
			return
		}
		_, _ = fmt.Fprint(w, `{"errcode":48001,"errmsg":"api unauthorized"}`)
	}))
	defer server.Close()
	for _, args := range [][]string{
		{"analytics", "api", "summary", "--begin-date", "2026-01-01", "--end-date", "2026-01-01"},
		{"draft", "product-card", "--product-id", "1", "--article-type", "newspic", "--card-type", "2"},
	} {
		expectAnalyticsError(t, runCLIAt(t.TempDir(), server.URL, nil, args...), "E_FORBIDDEN", 4)
	}
}

func expectAnalyticsError(t *testing.T, result cmdResult, code string, exit int) {
	t.Helper()
	env := decodeEnvelope(t, result.Stdout)
	if result.ExitCode != exit || env.OK || env.Error == nil || env.Error.Code != code || env.Error.Retryable {
		t.Fatalf("wanted error %s (exit %d non-retryable), got exit %d: %s", code, exit, result.ExitCode, result.Stdout)
	}
}
