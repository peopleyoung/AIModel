# 当前项目交接

内置 `provider=native` 直接封装官方 DeepSeek Harness。模型循环、工具执行和 JSONL 会话
由上游管理；Multica 保留任务调度、业务 API、模型网关、权限和结果交付。自研执行引擎、
SQL checkpoint、独立作业服务及专用执行 API 已移除。

- 实现与恢复边界：[运行文档](docs/engineering/deepseek-harness-runtime.zh.md)。
- 维护与构建：[开发者说明](server/internal/daemon/NATIVE_RUNTIME.md)。
- 当前实例运维：[部署指南](deploy/harness/README.md)。
- 标注与人工审核：[CVAT 流程](docs/engineering/cvat-agent-workflow.zh.md)。

当前实例入口为 <http://172.16.66.249:23000/login>，迁移 604 已应用，旧会话归档保留。
最近运行时修复包括原图子目录创建、技能落盘、业务环境传递和评论回复校验；实际部署
与回滚证据见 `.multica/harness-deploy/current-runtime-rollout` 指向的目录。升级须同时
安装完整 CLI 和相邻 `harness-runtime/`，版本标签不足以证明实际运行包已更新。

YANG-21 当前为 `in_review`：10 张原图与 14 个 AI 候选框已导入
[CVAT 任务 394](http://172.16.66.109:8080/tasks/394)，并完整回读核验。
[作业 751](http://172.16.66.109:8080/tasks/394/jobs/751) 待人工审核；草稿、AI 基线与收据
已附到议题。恢复时读取同一任务的最新人工修改，审核证据齐全后再发布正式数据版本。

研究、实现、审查和测试由主智能体直接完成。两份统一资产管理计划保留为尚未实现的
独立提案，其旧运行时假设需在实施前重新核对；不代表当前产品具备资产版本管理能力。
