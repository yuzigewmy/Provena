# Provena 本地能力和模型接入 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 未配置模型时也能使用本地功能，配置模型时看到确切缺项，完成配置后回到原操作。

**Architecture:** 沿用 CC-Switch 档案、隔离登录态、内置 CLI 定位器和现有角色路由。状态从后端一次计算，区分本机可调度与服务已验证。

**Tech Stack:** Go、SQLite、React 19、TypeScript、Vite 8，沿用仓库锁定版本。

**Spec:** [研发方案与版本决策书](2026-12-14-provena-roadmap.md) 第 1–8 节，基线 `df982e5`。

## Global Constraints

- 使用现有构建工具，核对基线为 Go 1.27.4、Node 24.20.0、pnpm 10.34.9。不引入依赖，不做无关重构，保留项目隔离、幂等、旧 API、双语和键盘操作。
- 下列测试、扩展字段和函数为拟议实现。每项先看到预期失败，再复跑同一用例。涉及网页时均执行 `pnpm --dir web run typecheck` 和 `pnpm --dir web run build`，并在临时工作区完成列出的浏览器验收。回归记录归入 `docs/acceptance.md`。
- 每个独立缺陷单独英文提交，测试与对应改动一起交付。文末各任务的英文短句为建议的提交主题，正文列明场景、行为和验证。本文使用仓库相对路径，文件组的共同目录在组首注明。
- Go 工作台目录为 `internal/workbench/`，页面目录为 `web/src/`。原有 READY 和 ARCHIVED 枚举只调整显示文案。保留已有主力、独立评审、项目级覆盖和同模型放行规则。
- 不在首页自动探测服务商，不读写宿主机登录目录。用户主动选择已有的只读导入与共享功能时仍按原边界工作。

## Review Focus

1. 新安装的 OAuth 档案没有登录文件，不能被显示为可用。R1。
2. 有本地凭据但 CLI 缺失、凭据过期或服务不可达，必须区分来源和验证程度。R1。
3. 全局默认和项目覆盖采用不同引擎，实际执行与展示应一致。R1、R3。
4. 资料仅挂载到本机 CLI 与真正发送给服务商的内容具有不同范围。R2 对接 A4。
5. 模型设置离开后返回，原模板、输入、项目和文件位置应保持，不能自行启动任务。R3。

---


### R1　可用性与调度采用同一条件 · W1–2 · 4/3/1 人日

**文件**　工作台改 `executor_bridge.go`、`executor_http.go`、`http.go`、`experiment_http.go`。在供应商模块核对 `internal/ccswitch/store.go`、改 `internal/ccswitch/probe.go`。页面改 `executorApi.ts`、`CCSwitchControlPlane.tsx`、`ProjectDetails.tsx`、`CreateProjectForm.tsx`、`i18n.ts`。测试新增工作台 `executor_readiness_test.go`，补 `internal/ccswitch/ccswitch_test.go`。

**契约**　扩展 `GET /api/v1/executor/status?projectId=…`，无项目时按全局路由。保留历史字段，增加 `roleReadiness` 和 `profileReadiness`。角色以 `executor.Role` 为键，档案以 appType 和 profileId 共同定位。提议 `(*ExecutorBridge).roleReadiness(ctx context.Context, projectID string, role executor.Role) roleReadiness`。响应仅给 UI 所需的引擎、档案 ID、模型名、缺项与可调度性。

| 字段 | 取值与用途 |
|---|---|
| prerequisites | 缺项数组，取值 missing_profile、missing_key、missing_login、missing_cli。按实际选中引擎列出，不能要求两个 CLI 同时具备 |
| dispatchable | 本机前提齐全，可尝试运行。独立于远端是否已验证 |
| verification | unchecked、local_only、passed、failed。状态查询只给前两种，后两种来自用户当次主动测试。切换档案或编辑后失效 |
| resolvedProfileId, engine, model | 最终候选的公开信息。存在自动回退时必须展示实际选中项 |

- [ ] 新增 `TestExecutorReadinessMatchesDispatch`、`TestOAuthProbeDoesNotImplyRemoteAuth`。空 HOME 加空运行目录，预置两个 OAuth 档案时可调度数为 0。档案被显式指定和自动选择均排除未登录 OAuth。仅装一个 CLI 且有对应凭据时可试运行，不要求另一引擎。旧版可复现 OAuth 仅凭档案类型被算为已配置、probe 未访问服务即返回成功。
- [ ] 回归命令为 `go test -count=1 ./internal/ccswitch ./internal/workbench -run 'TestExecutorReadiness|TestOAuthProbe|TestOpenSeeds|TestV12|TestWorkspaceComponents|TestCreateProjectStartWorkflow'`。先记录失败项，避免依赖真实账户。
- [ ] 在现有 `ResolveDispatch` 的主选与候补路径使用同一份本地凭据及组件判断，沿用 `hasIsolatedOAuthCred`、`cliReadyForApp` 及有效路由顺序。登录文件只能证明本地存在。OAuth 探测标为本地检查。已有 probe 请求按相同口径响应。不要把密钥、文件内容或完整路径加到状态、异常和事件。保留旧档案编辑所依赖的 configured 字段含义，面板改为统计可调度数。
- [ ] 用同一条件核对建项即启动、项目工作流、对话与项目覆盖。单独的只读本地核对、CSV 计算、仅保存建项不受模型限制。项目角标改为「已保存」，AI 状态另显。Word、LaTeX 继续使用原组件检查接口，用户需要时才运行。
- [ ] 复跑定向测试。浏览器核对无凭据、仅有档案、单引擎和项目覆盖四种情况。模拟一次鉴权失败，界面不得显示远端已通过。旧请求重放不会再次建项或扣调用次数。提交 `fix(runtime): align role readiness with isolated credentials and CLI dispatch`。

### R2　同步用户能看到的承诺 · W1–2 · 0/2/1 人日

**文件**　仓库根目录 `README.md`、`README.en.md`、`docs/questionnaire.md`。页面 `CCSwitchControlPlane.tsx`、`WorkflowPanel.tsx`、`WorkflowTemplateOptions.tsx`、`LiteraturePanel.tsx`、`QuestionnairePanel.tsx`、`i18n.ts`。依据为 `cmd/research-agent/main.go`、`internal/ccswitch/store.go`、`internal/workbench/executor_bridge.go`。

**契约**　仅改用户可见说明。核对安装命令、启动目录、模型档案和材料访问范围。验收依次进入模型连接、文献综述、市场调查和问卷发布页，记录原文与预期差异。

- [ ] 核对独立可执行文件与内置运行目录的边界。分别给出无模型启动、准备 `.provena/runtime`、本机档案设置、删除与重新连接步骤。说明手工保存的 API Key 可写入隔离库 `.provena/cc-switch/cc-switch.db`，登录态位于隔离 homes，工作区备份与模型配置分离。导入副本、只读共享和删除本地档案对宿主的影响分开写。移除仅环境变量、永不落盘的旧承诺，保留仍生效的组件变量。
- [ ] 对话当前可能开放项目资料供 CLI 读取。页面区分「本机可访问」「明确放入请求」「可能按工具调用发送」和联网检索，不能把挂载量当成已外发量。A4 接入前如实描述旧行为。
- [ ] 把「零编造引用」改为「核对文献登记信息，正文引用需复核」。手动检索仅列实际可用来源。A3 的自动校验结果另行显示。问卷在发布前、成功提示和复制区同时标识「当前地址仅供本机访问」，非回环访问写「填写者须能访问此工作台地址」，不宣称互联网可达。维持原监听范围。
- [ ] 在隔离环境核对中英文四个页面，执行 `go test -count=1 ./internal/workbench -run 'TestQuestionnaire|TestMarketResearch|TestRepositoryHygiene'`。凭据说明、核验承诺和问卷可达性分别独立提交，主题用 `docs(runtime): explain local profile storage and model access`、`fix(literature): describe metadata verification accurately`、`fix(survey): show the actual reach of response links`。

### R3　快速接入和原处继续 · W3–5 · 2/5/1 人日

**文件**　页面改 `App.tsx`、`CreateProjectForm.tsx`、`ProjectDetails.tsx`、`ModelConnection.tsx`、`CCSwitchControlPlane.tsx`、`WorkflowPanel.tsx`、`Conversation.tsx`、`executorApi.ts`、`i18n.ts`。工作台补 `executor_readiness_test.go`。不新设配置存储。

**接口**　沿用 `getExecutorStatus(projectId?, signal?)`、`upsertCCSwitchProfile`、`probeCCSwitchProfile`、`saveExecutorRouting`。页面回调 `onConfigureModel(role: ExecutorRole): void`，返回时以 `readinessRevision: number` 触发一次刷新，保留原组件实例。原有高级路由仍可进入。

- [ ] 建项填名称、目标、模板、赛事及启动方式，进入模型设置后返回。分别测成功、取消、连接失败、只保存项目、关闭侧栏、项目已有未保存稿。基线问题为提交前看不到对应角色的缺项，无法从提示直接完成配置后回到原动作。
- [ ] 首屏只给「先使用本地功能」「连接一个模型」「高级设置」。用户选档案、完成登录或密钥保存、主动测试并确认路由。默认只修改所需角色，不能无意覆盖已有盲审模型。沿用当前 API 的整组保存语义，保存前回读项目/全局范围及其余角色，路由变化时让用户刷新后确认。
- [ ] 对未配置的「立即启动」展示具体缺项和原地操作，允许改选仅保存。仅保存不调用模型。保留原表单、草稿和 requestId 生成逻辑。返回只刷新能力，用户再次显式确认才启动。严禁把配置值、密钥或稿件写入 URL。
- [ ] 新增 `TestExecutorReadinessProjectOverride`，断言返回后项目有效路由与调度匹配，其他角色和原始盲审策略未改。执行 `go test -count=1 ./internal/workbench -run 'TestExecutorReadiness|TestCreateWorkflowReplay|TestV12SameModel'`，并以浏览器复测上述情形。提交 `feat(onboarding): resume the original research action after model setup`。
