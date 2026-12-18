# Official WeChat Endpoint Coverage

This document maps `wechat-mp-cli` commands to the official WeChat Official Account documentation checked on 2026-06-12.

## Sources

- Draft box: <https://developers.weixin.qq.com/doc/subscription/api/draftbox/draftmanage/api_draft_add.html>
- Publish: <https://developers.weixin.qq.com/doc/subscription/api/public/api_freepublish_batchget.html>
- Comments: <https://developers.weixin.qq.com/doc/service/guide/product/comments.html>
- Analytics: <https://developers.weixin.qq.com/doc/offiaccount/Analytics/Graphic_Analysis_Data_Interface.html>
- Materials: <https://developers.weixin.qq.com/doc/offiaccount/Asset_Management/New_temporary_materials.html>

## Covered Article Workflow

| Official area | Endpoints | CLI commands |
| --- | --- | --- |
| Drafts | `/cgi-bin/draft/switch`, `/add`, `/update`, `/count`, `/batchget`, `/get`, `/delete` | `draft switch status/enable`, `draft create/update/count/list/get/delete` |
| Publish | `/cgi-bin/freepublish/submit`, `/get`, `/batchget`, `/getarticle`, `/delete` | `publish submit/status/list/get-article/delete` |
| Comments | `/cgi-bin/comment/open`, `/close`, `/list`, `/markelect`, `/unmarkelect`, `/delete`, `/reply/add`, `/reply/delete` | `comment open/close/list/mark/unmark/delete/reply-add/reply-delete` |
| Article analytics | `/datacube/getarticlesummary`, `/getarticletotal`, `/getuserread`, `/getuserreadhour`, `/getusershare`, `/getusersharehour`, `/getarticleread`, `/getarticleshare`, `/getbizsummary`, `/getarticletotaldetail` | `analytics article ...` |
| User analytics | `/datacube/getusersummary`, `/getusercumulate` | `analytics user summary/cumulate` |
| Materials used by articles | `/cgi-bin/media/uploadimg`, `/cgi-bin/material/add_material`, `/get_material`, `/get_materialcount`, `/batchget_material`, `/del_material` | `image upload`, `asset count/list/get/delete` |
| Temporary media | `/cgi-bin/media/upload`, `/get`, `/get/jssdk` | `asset temp upload/get/get-hd-voice` |
| Menu | `/cgi-bin/menu/create`, `/delete`, `/get_current_selfmenu_info`, `/addconditional` | `menu set/delete/get/addconditional` |
| Account QR codes | `/cgi-bin/qrcode/create` | `qrcode create` |
| Followers | `/cgi-bin/user/info`, `/cgi-bin/user/get` | `user info/list` |
| Follower tags | `/cgi-bin/tags/create`, `/get`, `/update`, `/delete`, `/cgi-bin/user/tag/get`, `/cgi-bin/tags/members/batchtagging`, `/batchuntagging` | `tag create/get/update/delete/members/tagging/untagging` |

## Issue #2 coverage and verification

| Area | Previous behavior | Implemented scope and limits |
| --- | --- | --- |
| Draft cover | Existing cover media ID; no coordinates on main | Keep the Oracle 2.35:1 and 1:1 flags, mapped to the documented `cover_info.crop_percent_list` of normalized coordinates on the original cover. Both create and update keep the two-step write confirmation. See [add](https://developers.weixin.qq.com/doc/subscription/api/draftbox/draftmanage/api_draft_add.html) and [update](https://developers.weixin.qq.com/doc/subscription/api/draftbox/draftmanage/api_draft_update.html). |
| Permanent upload | `image upload --type material` handles images | Extend the existing permanent material endpoint to voice, video, and thumbnails. The video description uses the documented multipart field. WeChat still verifies account permissions and such properties as audio duration. See [permanent upload](https://developers.weixin.qq.com/doc/subscription/api/material/permanent/api_addmaterial.html). |
| MCP media delivery | Standard CLI JSON and explicit file download | Image and supported audio blocks are opt-in; default CLI JSON is unchanged. Other binary media such as video use files, not invented content types. See [MCP tool responses](https://modelcontextprotocol.io/specification/2025-06-18/server/tools). |
| List pagination | One page for materials, drafts, and published items | Keep single-page defaults; add bounded opt-in traversal and resume offsets. See [materials](https://developers.weixin.qq.com/doc/subscription/api/material/permanent/api_batchgetmaterial.html), [drafts](https://developers.weixin.qq.com/doc/subscription/api/draftbox/draftmanage/api_draft_batchget.html), and [published items](https://developers.weixin.qq.com/doc/subscription/api/public/api_freepublish_batchget.html). |
| Additional APIs | Article and follower statistics; no command for these additional endpoints | Add read-only upstream-message and interface metrics, plus Official Account draft product-card lookup. The statistics endpoints are documented for certified enterprise Official Accounts/service accounts; product-card lookup uses the Official Account token directly, not third-party or cloud invocation. See [message statistics](https://developers.weixin.qq.com/doc/service/api/wedata/mess/api_getupstreammsg.html), [interface statistics](https://developers.weixin.qq.com/doc/service/api/wedata/api/api_getinterfacesummary.html), and [product cards](https://developers.weixin.qq.com/doc/subscription/api/draftbox/shop/api_ecsgetproductcardinfo.html). |

Message statistics are not a private inbox or a customer-service send/reply API. General WeChat Shop/provider product-management privileges are out of scope. Mocked writes do not demonstrate live account permissions.
