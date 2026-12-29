package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/fatecannotbealtered/wechat-mp-cli/internal/mpapi"
	"github.com/spf13/cobra"
)

// Group manifests deliberately accept no local paths or uploads: validate every
// article and bind its exact payload to the confirmation before any request.
type groupedArticle struct {
	Title        string `json:"title"`
	Author       string `json:"author,omitempty"`
	Digest       string `json:"digest,omitempty"`
	Content      string `json:"content"`
	CoverMediaID string `json:"cover_media_id"`
	PicCrop2351  string `json:"pic_crop_235_1,omitempty"`
	PicCrop11    string `json:"pic_crop_1_1,omitempty"`
	SourceURL    string `json:"source_url,omitempty"`
}

var groupMediaID = regexp.MustCompile(`^[A-Za-z0-9_=-]{1,256}$`)

func parseDraftGroup(raw string) ([]mpapi.Article, error) {
	if len(raw) > 65536 {
		return nil, fmt.Errorf("articles-json exceeds 65536 bytes")
	}
	var inputs []groupedArticle
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&inputs); err != nil {
		return nil, fmt.Errorf("invalid articles-json: %w", err)
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return nil, fmt.Errorf("articles-json must contain one array")
	}
	if len(inputs) < 2 || len(inputs) > 8 {
		return nil, fmt.Errorf("articles-json requires 2–8 articles")
	}
	articles := make([]mpapi.Article, 0, len(inputs))
	for i, x := range inputs {
		if strings.TrimSpace(x.Title) == "" || strings.TrimSpace(x.Content) == "" || !groupMediaID.MatchString(x.CoverMediaID) {
			return nil, fmt.Errorf("article %d requires title, inline HTML, and existing cover media ID", i)
		}
		if x.SourceURL != "" && (!strings.HasPrefix(x.SourceURL, "https://") || strings.ContainsAny(x.SourceURL, " \r\n\t")) {
			return nil, fmt.Errorf("article %d source_url must be HTTPS", i)
		}
		r, e := resolveDraft(draftInputOptions{title: x.Title, author: x.Author, digest: x.Digest, content: x.Content, coverMediaID: x.CoverMediaID, picCrop2351: x.PicCrop2351, picCrop11: x.PicCrop11, sourceURL: x.SourceURL, needOpenComment: -1, onlyFansCanComment: -1, uploadImages: false})
		if e != nil {
			return nil, fmt.Errorf("article %d: %w", i, e)
		}
		if len(localImageRefs(r.Doc.Images)) != 0 {
			return nil, fmt.Errorf("article %d contains local images; use already uploaded URLs", i)
		}
		articles = append(articles, mpapi.Article{Title: r.Title, Author: r.Author, Digest: r.Digest, Content: r.Doc.HTML, ContentSourceURL: r.SourceURL, ThumbMediaID: r.CoverMediaID, CoverInfo: r.coverInfo()})
	}
	return articles, nil
}

func createDraftGroup(cmd *cobra.Command) error {
	for _, flag := range []string{"title", "author", "digest", "content", "content-file", "markdown", "html", "cover-media-id", "cover-file", "pic-crop-235-1", "pic-crop-1-1", "source-url", "need-open-comment", "only-fans-can-comment", "upload-images"} {
		if cmd.Flags().Changed(flag) {
			return fail(ExitBadArgs, "E_VALIDATION", "--articles-json cannot be mixed with --"+flag, false)
		}
	}
	articles, err := parseDraftGroup(draftCreateArticlesJSON)
	if err != nil {
		return fail(ExitBadArgs, "E_VALIDATION", err.Error(), false)
	}
	previews := make([]map[string]any, len(articles))
	titles := make([]string, len(articles))
	for i, a := range articles {
		titles[i] = a.Title
		previews[i] = map[string]any{"index": i, "title": a.Title, "author": a.Author, "digest": a.Digest, "content_hash": sha256Hex(a.Content), "content_size": len(a.Content), "cover_media_id": a.ThumbMediaID, "cover_info": a.CoverInfo, "source_url": a.ContentSourceURL}
	}
	ok, err := confirmWrite("draft.create.group", map[string]any{"account": draftCreate.account, "articles": articles}, map[string]any{"article_count": len(articles), "articles": previews, "api_operation": "draft/add", "will_call_api": true})
	if err != nil || !ok {
		return err
	}
	cfg, account, token, err := accessToken(draftCreate.account)
	if err != nil {
		return fail(ExitBadArgs, "E_CONFIG", err.Error(), false)
	}
	client, err := apiClientFor(cfg, account)
	if err != nil {
		return handleError(err)
	}
	res, err := client.AddDraft(apiCtx(), token, mpapi.DraftAddRequest{Articles: articles})
	if err != nil {
		return handleError(err)
	}
	if res.MediaID == "" {
		return failWithDetails(1, "E_CREATE_UNVERIFIED", "Draft add acknowledged but media ID absent; do not retry or create again", map[string]any{"article_count": len(articles), "titles": titles}, false)
	}
	result := map[string]any{"account": account.Alias, "app_id": account.AppID, "media_id": res.MediaID, "article_count": len(articles), "titles": titles, "readback_status": "unknown"}
	readback, err := client.GetDraft(apiCtx(), token, res.MediaID)
	if err == nil {
		result["readback_status"] = "mismatch"
		if rows, ok := readback["news_item"].([]any); ok && len(rows) == len(articles) {
			match := true
			for i, row := range rows {
				v, ok := row.(map[string]any)
				if !ok || v["title"] != articles[i].Title || v["thumb_media_id"] != articles[i].ThumbMediaID {
					match = false
					break
				}
			}
			if match {
				result["readback_status"] = "verified"
			}
		}
	}
	if result["readback_status"] != "verified" {
		return failWithDetails(1, "E_CREATE_UNVERIFIED", "Draft add acknowledged; count/order/titles/covers not verified. Do not retry or create again", result, false)
	}
	return printData(result)
}
