package cmd

import (
	"errors"
	"math"

	"github.com/fatecannotbealtered/wechat-mp-cli/internal/output"
	"github.com/spf13/cobra"
)

// All three WeChat endpoints use zero-based item offsets and count in [1,20]:
// https://developers.weixin.qq.com/doc/service/api/material/permanent/api_batchgetmaterial.html
// https://developers.weixin.qq.com/doc/service/api/draftbox/draftmanage/api_draft_batchget.html
// https://developers.weixin.qq.com/doc/service/api/public/api_freepublish_batchget.html
const (
	wechatListPageSize = 20
	defaultListPages   = 20
	maxListPages       = 100
)

type wechatListPagination struct {
	offset   int
	count    int
	all      bool
	maxPages int
}

func (p *wechatListPagination) bind(cmd *cobra.Command) {
	cmd.Flags().IntVar(&p.offset, "offset", 0, "Zero-based item offset")
	cmd.Flags().IntVar(&p.count, "count", wechatListPageSize, "Items per request (1–20)")
	cmd.Flags().BoolVar(&p.all, "all", false, "Follow pages from --offset up to --max-pages")
	cmd.Flags().IntVar(&p.maxPages, "max-pages", defaultListPages, "Maximum pages with --all (1–100)")
}

func (p wechatListPagination) validate(cmd *cobra.Command) error {
	switch {
	case p.offset < 0:
		return fail(ExitBadArgs, output.ErrValidation, "--offset must be non-negative", false)
	case p.count < 1 || p.count > wechatListPageSize:
		return fail(ExitBadArgs, output.ErrValidation, "--count must be between 1 and 20", false)
	case p.offset > math.MaxInt-p.count:
		return fail(ExitBadArgs, output.ErrValidation, "--offset is too large to advance by --count", false)
	case p.maxPages < 1 || p.maxPages > maxListPages:
		return fail(ExitBadArgs, output.ErrValidation, "--max-pages must be between 1 and 100", false)
	case !p.all && cmd.Flags().Changed("max-pages"):
		return fail(ExitBadArgs, output.ErrValidation, "--max-pages requires --all", false)
	}
	return nil
}

// run preserves the upstream single-page fields. --all aggregates the original
// item array; item_count then means rows returned by this command and total_count
// remains the latest upstream total (the mutable list is not a snapshot).
func (p wechatListPagination) run(fetch func(offset, count int) (map[string]any, error)) (map[string]any, error) {
	offset := p.offset
	var merged map[string]any
	items := []any{}
	for pageCount := 1; ; pageCount++ {
		page, err := fetch(offset, p.count)
		if err != nil {
			return nil, handleError(err)
		}
		current, total, err := parseWechatListPage(page, p.count)
		if err != nil {
			if p.all {
				return nil, fail(0, output.ErrIntegrity, err.Error(), false)
			}
			// Old consumers in single-page mode receive upstream output as-is.
			return page, nil
		}
		if len(current) > math.MaxInt-offset {
			return nil, fail(0, output.ErrIntegrity, "WeChat list offset exceeded the supported range", false)
		}
		next := offset + len(current)
		hasMore := next < total
		if len(current) == 0 && hasMore {
			if p.all {
				return nil, fail(0, output.ErrIntegrity, "WeChat returned an empty page before total_count; pagination cannot advance", false)
			}
			return page, nil // No truthful continuation offset for this legacy response.
		}
		if !p.all {
			page["offset"] = p.offset
			page["has_more"] = hasMore
			if hasMore {
				page["next_offset"] = next
			}
			return page, nil
		}
		if merged == nil {
			merged = page
		}
		items = append(items, current...)
		if !hasMore || pageCount == p.maxPages {
			merged["item"] = items
			merged["item_count"] = len(items)
			merged["total_count"] = total
			merged["offset"] = p.offset
			merged["has_more"] = hasMore
			merged["pages"] = pageCount
			if hasMore {
				merged["next_offset"] = next
				merged["truncated"] = true
			}
			return merged, nil
		}
		offset = next
	}
}

func parseWechatListPage(page map[string]any, maxCount int) ([]any, int, error) {
	total, totalOK := nonnegativeListInteger(page["total_count"])
	count, countOK := nonnegativeListInteger(page["item_count"])
	items, itemsOK := page["item"].([]any)
	if !itemsOK && page["item"] == nil && countOK && count == 0 {
		itemsOK = true // Empty collections may omit item or set it to null.
	}
	if !totalOK || !countOK || !itemsOK || count != len(items) || count > maxCount {
		return nil, 0, errors.New("invalid WeChat page: expected total_count and consistent item_count/item")
	}
	return items, total, nil
}

func nonnegativeListInteger(raw any) (int, bool) {
	switch v := raw.(type) {
	case float64: // Map responses are decoded with encoding/json.
		if v >= 0 && v < float64(math.MaxInt) && v == math.Trunc(v) {
			return int(v), true
		}
	case int:
		if v >= 0 {
			return v, true
		}
	}
	return 0, false
}
