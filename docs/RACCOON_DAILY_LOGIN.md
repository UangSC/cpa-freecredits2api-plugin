# 小浣熊每日登录分析与实现（2026-11-29）

## 结论与实现

原适配器通过 `SupportsCheckinFor=false` 禁用了每日签到，并将签到实现指向一次性桌面端奖励。当前改为在自动排程和手动签到中调用官方客户端初始化使用的 `getUserSettingInfo`：

| 身份 | 请求 |
| --- | --- |
| 个人（组织码为空或 `personal`） | `GET /api/web/office/v3/setting_info` |
| 组织 | `GET /api/web/org/user/office/v1/setting_info`，携带 `X-Org-Code` |

响应必须包含 `code:0` 和有效的 `data` 对象。仅累加 `data.point_grant_popups` 中 `source:daily` 的正数 `points`，不把月度、新用户或桌面奖励混入每日收益，也不硬编码 300 积分。没有弹窗时记录每日登录请求已完成、收益为零，不推断为“今日已领取”。失败通过现有签到服务记录与重试。

一次性桌面端奖励仍使用原来的 `POST /api/web/desktop/v1/login/points/grant`，与每日登录分开。

## 静态证据

本机安装包 `package.json` 声明版本为 **1.2.1**。ASAR SHA-256：

`569ec989c1a206343867c55928e73af25708b181de58bcabe77dbeeef6ef6093`

REA 对原始 ASAR 中的 `package.json` 和 `out/_next/static/chunks/35005-38fc93f7e2a6862a.js` 进行了限定范围静态分析，证据 ID：

`ev_d5e2fc0be7c3c1a6ba681905491c09414754dc7b0b45e7a9f56b10407c6f8468`

该脚本中的 `getUserSettingInfo` 明确选择上述两个端点，将 `point_grant_popups` 发给积分弹窗事件，并从设置数据中移除弹窗字段。基址定义与组织判定也在该脚本中核对。

另以普通脚本直接读取包内 `56574.68d677177093cd21.js`，核对到：

- 登录初始化调用 `getUserSettingInfo`。
- `dailyGrantRule` 文案说明每日积分零点发放，默认当天过期，当天登录将有效期延长到 7 天。
- 弹窗的 `source:daily` 映射到每日积分；`desktop_login` 属于单独来源。
- 一次性桌面端奖励仍由独立的 POST 接口处理。

两个业务脚本的 SHA-256 分别为：

- `35005-38fc93f7e2a6862a.js`：`1a3802ba24c10194e04dbeeb8cd93a451ff59915bdd20da7c28ac25da31a3e51`
- `56574.68d677177093cd21.js`：`9c1cbefab152671560202dd44f2207c348023043c217104eb28fe16d2c23c4ea`

完整 REA 输出与提取的分析材料保留在本地忽略目录 `tmp/raccoon-analysis/raccoon/`，不提交官方客户端代码。

## 验证边界

依据客户端初始化调用和规则文案，将读取 `setting_info` 作为插件每日登录动作；服务端是否还依赖其他活跃请求、实际到账与有效期变化，仍需真实账号验证。静态分析不能证明运行时发放，更不能保证每个账号每天固定获得 300 积分。

REA 默认完整性检查发现四个包外原生模块与 ASAR 声明摘要不符，因此显式使用 `record-and-continue` 保留限制后完成静态分析。这些模块未执行；该证据不构成对整个安装包完整性的认证。REA 仅分析选定文件，另一业务脚本由直接读取交叉核对，未做完整客户端行为穷举。

本地测试覆盖个人与组织路由、实际每日积分、混合奖励、无弹窗、业务错误、401、429、缺失字段、损坏响应以及一次性奖励入口隔离。真实账号跨日到账、7 天有效期变化及线上部署尚未验收。
