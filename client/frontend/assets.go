// Package frontend 内嵌浏览器界面，由本地 Agent 同源提供，界面资源无需 Node 构建，图片按需直连白名单CDN；ReadOnlyFiles 同时向公开详情共享纯展示资源。
// 侧栏工作台见 docs/client-workspace.md，卡片/详情见 docs/client-catalog.md；平台凭据只经用户主动导入交给 Agent，不写入浏览器存储。
package frontend

import "embed"

//go:embed index.html downloads.js downloads.css local-videos.js local-videos.css local-player.js app.css catalog.css app.js library.js follow-search.js history.js new-uploads.js navigation.js cards.js detail.js detail-sources.mjs creator-videos.js images.js trend.mjs view.mjs favicon.svg
var Files embed.FS

// ReadOnlyFiles 只共享纯展示模块：数字/稳定字段差异和真实日采样图。
// backend/publicview 仅嵌入该白名单，不导入 Agent 的关注、发现或会话控制器。
// 构建依赖和公开边界见 docs/public-details.md。
//
//go:embed view.mjs trend.mjs
var ReadOnlyFiles embed.FS
