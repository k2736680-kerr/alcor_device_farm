# Alcor Device Farm · Agent 持久记忆

> GitHub：`k2736680-kerr/alcor_device_farm`（`~/AutoTestTools/Projects/alcor_device_farm`）

## 是什么

Alcor 评估体系中的**设备域**：Device Scheduler、宿主机、Docker Emulator、STF、Appium Endpoint、Device Farm Console。**不是**第二套 Case/Run/Eval 平台（业务在 Alcor + Worker Adapter）。

- 开发分支：`codex/device-farm-v2`（见 README）
- 首个真实负载联调：`dafit_auto_platform`

## 怎么跑 / 验证

以 `README.md`、`docs/05_step_by_step_implementation.md`、`docs/07_acceptance_test_plan.md` 为准。MVP 验收要真实 STF/Appium/DaFit，Mock 不能替代。

部署与运维：`deploy/` 子 README（server、stf、control-plane 等）。

## Mac 注意

- **主要开发与验收在 Linux 宿主机 / KVM / Docker**；Mac 适合读文档、改 Go/前端、跑部分单元测。
- 文档中旧路径 `D:/AutoTestTools/Projects/Alcor` 在 Mac 改为 `~/AutoTestTools/Projects/Alcor`。
- SSH/密钥放 `~/AutoTestTools/Secrets/Ssh/`，名称见 `deploy/server/secrets/README.md`，勿写入 AGENTS 值。

## Secrets（仅位置）

- `deploy/server/secrets/` — 模板与说明，真实值本机挂载

---

# 项目开发强制规则

1. 修改或新增代码前，必须阅读：
   - `docs/reference/app_evaluation_device_farm_design.md`
   - `docs/reference/alcor_next_generation_plan.txt`
   - `docs/00_scope_and_boundaries.md`
   - `docs/01_existing_capability_reuse_matrix.md`
   - `docs/02_architecture_alignment.md`
   - `docs/03_alcor_generation_alignment.md`
   - `docs/04_mvp_functional_spec.md`
   - `docs/05_step_by_step_implementation.md`
   - `docs/07_acceptance_test_plan.md`
   - `docs/adr/0001_project_origin_and_dafit_reuse.md`
   - `docs/adr/0003_authoritative_design_precedence.md`
   - `docs/adr/0004_align_with_alcor_next_generation.md`
   - `docs/adr/0005_fixed_two_device_pool.md`
   - `docs/adr/0006_fixed_min_ready_warm_pool.md`
   - `docs/adr/0007_per_image_runtime_selection.md`
   - `docs/adr/0008_single_emulator_acceptance_profile.md`
   - `docs/adr/0009_device_farm_control_console.md`
2. 开发前必须先搜索以下现有项目，确认没有可直接复用的能力：
   - `~/AutoTestTools/Projects/Alcor`（旧：`D:/AutoTestTools/Projects/Alcor`）
   - `~/AutoTestTools/Projects/dafit_auto_platform`
3. 本项目只实现设备域。禁止新增新版 Alcor 业务域的 Case、Dataset、Target、Config、Run、RunAttempt、评分、业务报告、Artifact 业务索引和发布门禁。
4. 禁止在本项目重写 DaFit 已有的 Appium WebDriver 执行、页面对象、元素动作、断言、证据、Runner 和 HTML/JSON 报告。
5. STF 只通过 Adapter 使用。禁止重写 STF 的远程看屏、设备日志、文件管理、claim、release 和 remoteConnect。
6. Appium Adapter 只管理 Endpoint、端口和健康状态，不执行 DaFit 业务步骤。
7. 只有 `docs/01_existing_capability_reuse_matrix.md` 标记为“允许新建”的能力可以直接实现。出现新能力时，必须先更新复用矩阵或新增 ADR。
8. 新增功能必须具有单一职责；不得通过复制现有文件形成第二套兼容实现。
9. 设备农场内部能力以 `app_evaluation_device_farm_design.md` 为基线；Alcor 平台业务对象、接口、存储、评估前端和集成边界以 `alcor_next_generation_plan.txt` 为最新基线。设备农场独立控制后台按 `docs/adr/0009_device_farm_control_console.md` 实施；其他冲突按 `docs/03_alcor_generation_alignment.md` 和 ADR-0004 处理，禁止继续沿用旧 Alcor 假设。
10. 本仓库不得发展成第二套评估平台、第二套 Eval Console 或第二套 Run/Result 数据库；允许建设只操作 Device、Image、Host、Pool、Reservation、设备域审计和 STF 受控入口的 Device Farm Console，设备域仍通过新版 Worker 的 Device Farm Adapter 接入。
11. 新增 API、表、状态或模块前，必须在 `docs/02_architecture_alignment.md` 和 `docs/03_alcor_generation_alignment.md` 找到对应项；找不到时先更新对齐表并说明依据。
12. 禁止把本地旧版 Alcor master 的 `test_items`、`eval_tasks`、整数 ID、本地 `/tasks` 报告路径和进程内 goroutine 执行方式写入新的设备接口；旧版只用于理解历史和迁移来源。
13. 开发任务必须使用 `docs/05_step_by_step_implementation.md` 中的编号和顺序；未满足该任务验收标准、未保存证据时不得标记 completed 或进入依赖它的任务。
14. MVP 整体验收以 `docs/07_acceptance_test_plan.md` 为准；Mock 通过不得替代 Linux KVM、Docker Emulator、STF、Appium 和 DaFit 的真实验收。
15. 每个 DF 任务通过验收并更新证据后，必须单独执行一次 Git commit。提交说明使用简洁、直白的中文，直接说明该步骤完成了什么；未通过验收的任务不得以完成名义提交。
