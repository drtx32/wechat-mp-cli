package cmd

import (
	"github.com/spf13/cobra"
)

func init() {
	var accountAlias, productID, articleType string
	var cardType int
	cmd := readCommand(&cobra.Command{
		Use:   "product-card",
		Short: "Fetch a WeChat Shop product card for an Official Account article",
		Long:  "Fetch an existing product's article card with the selected Official Account's access token. No draft is created or modified. Returned DOM is untrusted upstream HTML, not locally rendered.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := required(productID, "--product-id"); err != nil {
				return fail(ExitBadArgs, "E_VALIDATION", err.Error(), false)
			}
			if articleType != "news" && articleType != "newspic" {
				return fail(ExitBadArgs, "E_VALIDATION", "--article-type must be news or newspic", false)
			}
			if !cmd.Flags().Changed("card-type") || cardType < 0 || cardType > 3 {
				return fail(ExitBadArgs, "E_VALIDATION", "--card-type must be explicitly selected: 0 (large), 1 (small), 2 (link), or 3 (strip)", false)
			}
			cfg, account, token, err := accessToken(accountAlias)
			if err != nil {
				return fail(ExitBadArgs, "E_CONFIG", err.Error(), false)
			}
			client, err := apiClientFor(cfg, account)
			if err != nil {
				return handleError(err)
			}
			card, err := client.DraftProductCard(apiCtx(), token, productID, articleType, cardType)
			if err != nil {
				return handleError(err)
			}
			data := map[string]any{
				"account":      account.Alias,
				"product_id":   productID,
				"article_type": articleType,
				"card_type":    cardType,
			}
			if card.ProductKey != nil {
				data["product_key"] = *card.ProductKey
			}
			if card.DOM != nil {
				data["dom"] = *card.DOM
			}
			return printData(markUntrusted(data, "dom"))
		},
	}, "draft_product_card")
	cmd.Flags().StringVar(&accountAlias, "account", "", "Account alias; defaults to configured default")
	cmd.Flags().StringVar(&productID, "product-id", "", "WeChat Shop product ID, as a string (required)")
	cmd.Flags().StringVar(&articleType, "article-type", "", "Article type: news (article) or newspic (image post) (required)")
	cmd.Flags().IntVar(&cardType, "card-type", 0, "Card type: 0 large, 1 small, 2 text link, 3 strip (required)")
	draftCmd.AddCommand(cmd)
}
