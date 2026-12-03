# 贡献指南

## 范围与分支

目标仓库为 [ZolNit-Node](https://github.com/Zolmid/ZolNit-Node)，初始默认分支为 `main`。先阅读 [本地开发指南](DEVELOPMENT.md)，基于维护者指定的目标分支创建短期主题分支，例如 `fix/panel-retry` 或 `docs/local-dev`。动手前运行 `git status --short`，保留他人的未提交修改；一次 PR 聚焦一个可审查的行为，说明依赖、兼容性、配置及运维影响。安全问题通过维护者指定的私密渠道报告，不在公开 issue 放真实密钥、用户数据或可直接利用的材料。

本项目上传使用 GitHub 账号 `Zolmid`。提交前核对当前仓库身份和 GitHub 认证身份。

```sh
git status --short
git config user.name
git config user.email
gh api user --jq .login
```

新提交的作者和提交者使用 `Zolmid <208783544+Zolmid@users.noreply.github.com>`；如需设置，在本仓库使用 `git config --local user.name Zolmid` 和 `git config --local user.email 208783544+Zolmid@users.noreply.github.com`。保留合入的上游原作者；不要擅自重写已有历史。核对推送 remote 和 GitHub 账号后再按授权创建提交和 PR，勿 force push 或直接合并主分支。

在干净工作区从当前 `origin/main` 创建主题分支，按文件暂存变更。

```sh
git fetch origin main
git switch -c fix/panel-retry origin/main
# 修改源码和对应回归测试后，按实际变更路径替换示例。
git add -- internal/panel/client.go internal/panel/client_test.go
git diff --cached --check
git diff --cached
git commit -m 'Fix panel retry after a transient error'
git push -u origin fix/panel-retry
gh pr create --base main --head fix/panel-retry
```

外部贡献者把主题分支推送到自己的 fork，再将 PR 的目标设为 `Zolmid/ZolNit-Node:main`。审核时若 `main` 已前进，可在原主题分支合入最新 `origin/main`，复跑相关检查后正常推送。

## 验证与 PR

1. 按开发指南选择受影响包做快速测试，添加能覆盖行为的回归；最终运行完整格式、模块、vet、测试、race、双架构构建和 workflow lint。若不能执行，写明具体命令、原因和影响。
2. 查看 `git diff --check`、`git diff` 和 `git status --short`，确认无凭据、运行时配置、生成二进制、无关源码或依赖锁定变化。提交内容应只包含授权范围。
3. PR 描述包含问题与触发条件、行为变化、验证命令及结果、兼容和回滚考虑、未验证事项，并链接关联问题。明确源码、本地测试、CI 构建、实机和生产验证属于不同证据。
4. 等待最新提交的 `CI Gate` 成功并解决所有审核对话。`main` 通过 PR 更新。门禁要求格式、模块校验、vet、测试、race、工作流检查和两个 Linux 架构构建全部成功。查看 `Advisory scan (informational)` 的日志，跟踪公告和扫描异常。涉及认证、计费或协议兼容性的变更请另一位维护者复核。

## 上游同步

公开上游参考仓库为 `https://github.com/cedar2025/Xboard-Node.git`，本次引入的固定基线为 `v1.13`（`0a29338e1f102a462363ce3527417029f89bab28`）。基线不是“最新”声明：同步前记录当前 HEAD、工作区和上游目标 commit；在独立分支审查差异、许可证与本地补丁，再选择适当的合并或逐个引入方式，保留上游作者并运行完整回归。不得以更新上游或依赖为借口覆盖本地功能；同步及远端写入需按当次授权执行。

## 发布和回滚交接

push 和 PR 工作流以只读权限执行验证。`install.sh`、Dockerfile 示例和 `xbctl upgrade` 保留上游发布路径。ZolNit 生产交付使用经批准的源码提交、构建产物和独立的运维授权。

交接给部署负责人时提供审查过的 commit、构建命令和标签、目标架构、测试及缺口、配置兼容性、可观察的健康和业务验收步骤，以及上一可用版本与回滚负责人。实际备份、回滚、生产凭据与服务操作由获授权的运维执行；保留回滚所需的既有产物和配置，先确认恢复路径再变更。不要把 CI 成功当作真实线路或生产部署验收。
