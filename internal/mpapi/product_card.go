package mpapi

import "context"

// DraftProductCard is the subset of the getcardinfo API's result that can vary
// by requested card and article type. DOM is remote, untrusted HTML.
type DraftProductCard struct {
	ProductKey *string `json:"product_key"`
	DOM        *string `json:"DOM"`
}

// DraftProductCard fetches a product card using an Official Account token,
// not the separate merchant Goods API or third-party authorizer token.
func (c *Client) DraftProductCard(ctx context.Context, accessToken, productID, articleType string, cardType int) (DraftProductCard, error) {
	var out DraftProductCard
	err := c.postJSON(ctx, accessToken, "/channels/ec/service/product/getcardinfo", struct {
		ProductID   string `json:"product_id"`
		ArticleType string `json:"article_type"`
		CardType    int    `json:"card_type"`
	}{ProductID: productID, ArticleType: articleType, CardType: cardType}, &out)
	return out, err
}
