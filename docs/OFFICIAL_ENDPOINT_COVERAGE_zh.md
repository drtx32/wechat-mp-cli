# 微信官方端点覆盖说明

本文档记录 `wechat-mp-cli` 与微信官方公众号文档的端点对照。检查日期：2026-06-12。

## 来源

- 草稿箱：<https://developers.weixin.qq.com/doc/subscription/api/draftbox/draftmanage/api_draft_add.html>
- 发布：<https://developers.weixin.qq.com/doc/subscription/api/public/api_freepublish_batchget.html>
- 留言管理：<https://developers.weixin.qq.com/doc/service/guide/product/comments.html>
- 数据统计：<https://developers.weixin.qq.com/doc/offiaccount/Analytics/Graphic_Analysis_Data_Interface.html>
- 素材管理：<https://developers.weixin.qq.com/doc/offiaccount/Asset_Management/New_temporary_materials.html>

## 已覆盖的文章主链路

| 官方领域 | 端点 | CLI 命令 |
| --- | --- | --- |
| 草稿 | `/cgi-bin/draft/switch`, `/add`, `/update`, `/count`, `/batchget`, `/get`, `/delete` | `draft switch status/enable`, `draft create/update/count/list/get/delete` |
| 发布 | `/cgi-bin/freepublish/submit`, `/get`, `/batchget`, `/getarticle`, `/delete` | `publish submit/status/list/get-article/delete` |
| 留言 | `/cgi-bin/comment/open`, `/close`, `/list`, `/markelect`, `/unmarkelect`, `/delete`, `/reply/add`, `/reply/delete` | `comment open/close/list/mark/unmark/delete/reply-add/reply-delete` |
| 图文/发表内容数据 | `/datacube/getarticlesummary`, `/getarticletotal`, `/getuserread`, `/getuserreadhour`, `/getusershare`, `/getusersharehour`, `/getarticleread`, `/getarticleshare`, `/getbizsummary`, `/getarticletotaldetail` | `analytics article ...` |
| 用户数据 | `/datacube/getusersummary`, `/getusercumulate` | `analytics user summary/cumulate` |
| 文章相关素材 | `/cgi-bin/media/uploadimg`, `/cgi-bin/material/add_material`, `/get_material`, `/get_materialcount`, `/batchget_material`, `/del_material` | `image upload`, `asset count/list/get/delete` |
| 临时素材 | `/cgi-bin/media/upload`, `/get`, `/get/jssdk` | `asset temp upload/get/get-hd-voice` |
| 自定义菜单 | `/cgi-bin/menu/create`, `/delete`, `/get_current_selfmenu_info`, `/addconditional` | `menu set/delete/get/addconditional` |
| 账号二维码 | `/cgi-bin/qrcode/create` | `qrcode create` |
| 粉丝 | `/cgi-bin/user/info`, `/cgi-bin/user/get` | `user info/list` |
| 粉丝标签 | `/cgi-bin/tags/create`, `/get`, `/update`, `/delete`, `/cgi-bin/user/tag/get`, `/cgi-bin/tags/members/batchtagging`, `/batchuntagging` | `tag create/get/update/delete/members/tagging/untagging` |

## Issue #2：覆盖与验收

| 范围 | 原有行为 | 本次处理与限制 |
| --- | --- | --- |
| 草稿封面 | 传永久素材 ID，主分支没有封面坐标 | 保留 Oracle 的两种命令参数，统一映射到官方的 `cover_info.crop_percent_list`。图文稿仅支持 2.35:1 和 1:1；四坐标为原图归一化值。创建与更新均沿用原有写入确认，不上传第二张封面。见[新增草稿](https://developers.weixin.qq.com/doc/subscription/api/draftbox/draftmanage/api_draft_add.html)、[更新草稿](https://developers.weixin.qq.com/doc/subscription/api/draftbox/draftmanage/api_draft_update.html)。 |
| 永久素材上传 | `image upload --type material` 已覆盖图片 | 扩展语音、视频和缩略图；继续复用永久素材上传接口，不复制图片入口。视频按文档构造 description，账号权限与语音时长等由微信最终校验。见[新增永久素材](https://developers.weixin.qq.com/doc/subscription/api/material/permanent/api_addmaterial.html)。 |
| MCP 素材返回 | 默认 CLI JSON，显式文件下载 | 图片、支持的音频可显式返回 MCP 内容；默认仍是 CLI JSON，其他二进制（如视频）走文件，不伪造内容块。见 [MCP 工具响应](https://modelcontextprotocol.io/specification/2025-06-18/server/tools)。 |
| 列表分页 | 素材、草稿、发布列表为单页 | 按官方的 offset/count 分页，新增有上限的显式遍历与继续位置；未启用遍历仍只读一页。见[素材](https://developers.weixin.qq.com/doc/subscription/api/material/permanent/api_batchgetmaterial.html)、[草稿](https://developers.weixin.qq.com/doc/subscription/api/draftbox/draftmanage/api_draft_batchget.html)、[发布](https://developers.weixin.qq.com/doc/subscription/api/public/api_freepublish_batchget.html)。 |
| 扩展接口 | 已有文章/用户统计，未覆盖以下接口 | 只读消息统计、接口统计和公众号草稿商品卡片查询，统计接口面向企业认证的公众号/服务号；商品卡片接口需直接使用公众号令牌，不支持第三方平台或云调用。不读取私信正文，不改商品、不发送消息。见[消息统计](https://developers.weixin.qq.com/doc/service/api/wedata/mess/api_getupstreammsg.html)、[接口统计](https://developers.weixin.qq.com/doc/service/api/wedata/api/api_getinterfacesummary.html)、[商品卡片](https://developers.weixin.qq.com/doc/subscription/api/draftbox/shop/api_ecsgetproductcardinfo.html)。 |

这里的消息统计不是私信收件箱，也不是客服消息收发。公众号商品卡片使用公众号 access token；通用微信小店服务商权限和商品管理不在范围内。写入验收只使用模拟 API；不据此宣称真实账号已有接口权限。
