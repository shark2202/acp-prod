# 应用级 GenUI 设计

状态：已定稿、已实现并通过独立验收（第五轮 137/0/5；后续轮次修复：G08 样本内达标、货币成本未触发、真实模型样本 N=1；G09/G10 已验收）。当前 main `47e2b41`。验收记录见 [验收台账](verification-log.md)；设计状态最终以 codex 确认为准。

状态：随 [共享需求](README.md) 的状态段。权威需求来源：[docs/11-prd.md](../../docs/11-prd.md)、[README.md](README.md)、[terminal.md](terminal.md)。

[需求与验收](README.md) · [状态机与证明](proof.md)

[终端投影设计](terminal.md) 定义共享语义、终端能力协商和可选交接。下表的 React 宿主、浏览器存储和页面路由仅适用于 WebUI。TUI 可独立加载同版本的语义模板。

## 所有权与接口

选择“生成声明式定义，宿主解释执行”。直接生成任意 React 源码会把业务代码、凭据边界和迁移逻辑交给模型。仅在聊天气泡里调用 OpenUI 又无法改变根导航和页面树。

| 所有者 | 输入与输出 | 持久状态 |
| --- | --- | --- |
| 提案器 | propose(intent, publicCapabilities, base) → Draft | 只有候选内容，不能签发授权 |
| 编译器 | compile(Draft, registry, policy) → Plan 或逐字段错误 | 无。只从受信注册表解析组件、查询与命令 |
| 版本库 | publish(scope, expectedRevision, Plan) → Revision 或 Conflict | 不可变定义、父版本、模式版本、摘要、操作者和当前指针 |
| 可信 React 宿主 | mount(Plan, scopeEpoch) → View | 仅内存中的焦点、选中项、当前挂载与订阅 |
| 绑定器 | bind(queryRef, args, generation) → 数据快照或增量 | 按作用域、版本、查询和参数分区的短期缓存 |
| 动作网关 | submit(intent, confirmation, key) → Receipt 或 Rejection | 业务服务持有授权决定、幂等记录及审计，浏览器不自证成功 |

首版定义按用户、工作空间、环境、工作台隔离保存在浏览器本地事务库。多标签页在同一读写事务比较版本并推进指针。会话或权限变更使当前挂载失效，复用结构须重新编译。跨设备共享需要另行评审版本服务。访问令牌、审批凭据、工具输出、原始查询结果和表单输入禁止进入定义。文本常量只允许审定文案或用户明确保存的非敏感标签。

## 跨端投影

Headless 的公开业务响应与事件是共同输入。两端按资源 ID、状态版本和权限构建本地视图。WebUI 的页面树、浏览器路由、主题和沙箱不进入服务端任务协议。TUI 通过 CLI 适配器按终端宽度、可交互性和可用命令选择表格、列表或纯文本。终端不依赖 React，不解释 OpenUI Lang 为可执行指令。只读仪表盘与显式发送消息分开，风险操作交给可信 CLI 或 API。

每个客户端维护自己的代际、游标和布局。相同业务意图的重试共用服务端幂等语义。两个不同意图竞争同一审批时，服务端还须检查资源版本与终态。I5 只覆盖同键重放。[跨端证明](terminal-proof.md) 另建共享审批模型，仍须对真实服务做并发测试。客户端断开不会释放已受理任务的执行资源。

## 定义协议示例

以下是提案格式，不是现有 OpenUI Lang 或已发布的服务端接口。Agent 只能引用注册表内的符号。主题选择受限令牌，页面名只解析到宿主自己的路由空间。

```json
{
  "schema": 1,
  "base": 7,
  "theme": "compact",
  "home": "attention",
  "navigation": {"placement": "top", "items": ["attention", "sessions"]},
  "pages": {
    "attention": {"root": "summary"},
    "sessions": {"root": "list"}
  },
  "nodes": {
    "summary": {"kind": "Grid", "columns": {"wide": 2, "narrow": 1}, "children": ["count", "link"]},
    "count": {"kind": "Metric", "query": "pendingCount"},
    "link": {"kind": "Button", "label": "查看会话", "action": "showSessions"},
    "list": {"kind": "SessionList", "query": "sessions"}
  },
  "queries": {"pendingCount": "approvals.pendingCount", "sessions": "sessions.page"},
  "actions": {"showSessions": {"kind": "navigate", "page": "sessions"}}
}
```

## 从候选到工作台

1. **草拟**。用户明确请求重组或启用预授权布局策略后才接受应用级提案。流式内容在隔离预览中拼装，不启动查询、不执行命令。普通 OpenUI 消息只能渲染在消息区域。
2. **编译**。先限制字节、节点、嵌套深度、展开后实例数和订阅数。拒绝重复键、未知版本、重复路由、悬空引用、环、任意 HTML、脚本、CSS 和 URL。所有页面都从导航可达，首页存在。页面内组件形成无共享子树的有限森林。导航允许返回前页，导航边不参与组件递归。每个查询和动作按签名验证参数、作用域和能力。编译完成前再次核对身份。
3. **发布**。生成差异预览。局部补丁只在指定基线的副本上应用，完整重验后原子发布。指针变化时重新核对当前作用域并整体切换，旧视图立即失去提交资格。挂载异常进入可信恢复页。回滚复制历史定义并重新验证，使用新修订号。迁移逐版执行，保留原始快照。无法迁移时退回内置模板。
4. **渲染**。React 管理根容器、焦点、内部路由与生命周期。OpenUI 使用受限组件库呈现业务内容。Markdown 只处理文本。MCP Apps 走单独的隔离宿主。可信操作区处于生成树之外，禁用覆盖它的组件定位、样式和全屏能力。直接链接找不到目标时回到当前首页并解释原因。
5. **更新**。先读取带水位的快照再从水位续订。分页和参数变化创建新绑定代际。仅对相同绑定比较游标，重复丢弃，缺口先重取快照。跨标签页广播仅作失效提示。权限变化清空旧缓存并解绑，迟到响应仍须校验代际。不可验证权限时隐藏敏感数据。
6. **执行**。本地导航和排序不产生业务写入。生成内容只能提出动作意图，不能指定任意请求。操作注册表决定风险，可信区域展示服务端规范化的目标与参数。确认绑定身份、作用域、动作摘要、版本、有效期和一次性标识。提交时重新鉴权。相同意图重投使用相同键，异参拒绝。无持久去重能力时不自动重放，结果未知先对账。已受理的后台任务不因布局切换而撤销。

## 接入现有项目

AppShell `webui/src/app/AppShell.tsx` 与 router `webui/src/app/router.tsx` 逐步收缩为可信宿主和通用工作台路由。登录、恢复和应急路径由宿主保留。组件库 `webui/src/openui/acpLibrary.tsx` 提供可注册视图。动作适配 `webui/src/openui/actions.ts` 现有参数和 scope 检查不足以证明端到端授权。接入前必须统一检查工具调用、应用动作、检查器按钮与扩展消息，防止旁路。

先验证本地模板切换，再接入生成器。旧前端和新前端消费相同公开 API。停用 GenUI 后仍可用原工作台或纯 API，定义发布失败不能让 Agent 重跑任务。
