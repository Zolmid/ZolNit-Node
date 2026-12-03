# 本地开发指南

本指南覆盖节点软件开发和离线回归。示例使用合成凭据及独立测试配置。公开上游基线为 `cedar2025/Xboard-Node` 的 `v1.13`（`0a29338e1f102a462363ce3527417029f89bab28`）。当前源码版本以 `git rev-parse HEAD` 和工作区状态为准。

## 结构与数据流

- `cmd/xboard-node` 是进程入口：读取配置、启动实例和健康接口，监听配置变更并重启服务；`cmd/xbctl` 是管理 CLI，很多子命令操作系统服务和 `/etc/xboard-node`。
- `internal/config` 解析、继承和验证配置；`internal/controlplane` 将面板、machine 或本地控制源转换为节点状态；`internal/panel` 实现 REST、握手和 WebSocket；`internal/machine` 管理面板下发的节点。
- `internal/model` 归一化配置，`internal/service` 协调内核和同步，`internal/kernel/singbox`、`internal/kernel/xray` 将配置转换并运行嵌入式内核；`internal/tracker`、`internal/traffic`、`internal/limiter`、`internal/monitor`、`internal/cert` 分别处理跟踪、流量、限速、监控、证书。地理数据由 `internal/kernel/geodata` 管理。
- `config.yml.example` 是配置入口；路由、出站和 DNS 提供商的格式另见 README 中的专题文档。以代码和对应测试为当前行为依据。

## 工具与构建

安装 Git、make 和 `go.mod` 指定的 Go 1.26。首次构建需要从 Go 模块代理下载 `go.sum` 锁定的模块。race 检查需要 CGO 和平台支持的 C 编译器。CI 在 Linux/amd64 上运行完整测试，并交叉构建 Linux/arm64。

```sh
git clone https://github.com/Zolmid/ZolNit-Node.git
cd ZolNit-Node
go version
go mod download
go mod verify
make build
./xboard-node -v
./xbctl version
./xbctl help
make build-linux        # xboard-node-linux-amd64, xbctl-linux-amd64
make build-linux-arm64  # xboard-node-linux-arm64, xbctl-linux-arm64
```

进程仅使用 `-c PATH`（默认 `config.yml`）和 `-v`；命令行的权威列表来自 `./xbctl help`。`make build` 的节点标签是 `with_quic with_utls with_wireguard with_clash_api`；Linux 两个目标还带 `with_acme`。CI 的 vet、test、race 和交叉编译使用包含 `with_acme` 的 Linux 标签全集，排查功能差异时应重建并对照标签。`Dockerfile` 的节点构建目前不带 `with_acme`，容器与 Linux 产物的能力不能假定完全相同。`xbctl` 的系统管理、升级和卸载命令会影响主机；本地验证使用 help/version，不运行 `make install`。

## 隔离测试的假面板与测试身份

现有 Go 测试自带内存假面板，不需要启动真实面板或提供密钥：`internal/panel/client_test.go` 使用 `httptest.NewServer` 和 `test-token`；`internal/controlplane/panel_test.go` 模拟 `/api/v2/server/handshake`、`/api/v1/server/UniProxy/config` 和 `/api/v1/server/UniProxy/user`；WebSocket 假服务在 `internal/panel/ws_test.go`。`httptest` 自动选择回环地址上的空闲端口，进程退出后关闭。测试 UUID `11111111-1111-1111-1111-111111111111` 仅用于测试，不能当作凭据使用。针对这些接口修改时优先扩展这些 fixture，不要把真实令牌复制到测试或日志。

```sh
TAGS='with_quic with_utls with_wireguard with_acme with_clash_api'
go test -tags "$TAGS" -count=1 -v ./internal/panel ./internal/controlplane
```

需要手动启动进程时，可使用独立配置目录和 standalone 模式，无须面板。以下是本地实验配置，端口请先检查是否空闲；运行时目录和证书数据由配置路径推导。实际可用协议及字段以 `internal/config/standalone.go` 和对应测试为准：

```yaml
# 保存到独立临时目录中的 config.yml，不提交
kernel:
  type: xray
health_port: 0
cert:
  cert_mode: none
standalone:
  enabled: true
  node:
    protocol: vless
    listen_ip: 127.0.0.1
    server_port: 18443
    network: ws
    network_settings:
      path: /ws
  users:
    - id: 1
      uuid: "11111111-1111-1111-1111-111111111111"
```

运行 `./xboard-node -c /绝对路径/config.yml`，用 Ctrl-C 停止。`health_port: 0` 关闭健康接口；如设置非零端口，入口当前监听所有网卡的该端口，`GET /healthz` 仅表示进程健康端点响应，**不能证明节点线路、面板同步或数据转发正常**。只在隔离环境使用并防火墙限制。配置还可能打开节点监听端口，确保 `listen_ip` 和网络隔离符合测试环境。

若需要模拟完整面板进程，现有 fixture 仅覆盖各自测试场景，不是完整可部署面板；需按测试中实际请求补齐响应，包括轮询、上报、WebSocket 或 machine 接口。不要将示例 token 放进 shell 参数、URL、提交或工单；真实面板令牌可通过配置的 `token_env` 间接读取，但生产接入需单独授权。默认面板请求路径可能携带 token 查询参数，收集日志和网络跟踪前应脱敏。

## 提交前检查和回归选择

与 CI 相同的必需检查（Linux 对 race 的结果为准）：

```sh
export GOFLAGS=-mod=readonly
TAGS='with_quic with_utls with_wireguard with_acme with_clash_api'
git ls-files -z '*.go' | xargs -0 gofmt -l --
go mod download && go mod verify
go vet -tags "$TAGS" ./...
go test -tags "$TAGS" -count=1 ./...
go test -race -tags "$TAGS" -count=1 ./...
make build-linux VERSION="$(git rev-parse HEAD)" BUILD_TIME="$(git log -1 --format=%cI)"
make build-linux-arm64 VERSION="$(git rev-parse HEAD)" BUILD_TIME="$(git log -1 --format=%cI)"
actionlint
```

macOS 开发机可使用 OrbStack 提供的 Linux 容器运行完整测试和 race：

```sh
docker --context orbstack run --rm -v "$PWD:/src:ro" -w /src golang:1.26 sh -ec '
  export GOFLAGS=-mod=readonly
  TAGS="with_quic with_utls with_wireguard with_acme with_clash_api"
  go mod download && go mod verify
  go vet -tags "$TAGS" ./...
  go test -tags "$TAGS" -count=1 ./...
  go test -race -tags "$TAGS" -count=1 ./...
'
```

容器使用只用于本地开发的工作区和网络；不要挂载生产配置或凭据。容器是当前主机的 Linux 架构，不能替代两个 Linux 架构的交叉编译或目标机器运行验收。受限 macOS 沙箱的一次原生完整 race 中，沙箱拒绝 `netstat` 网络接口数据访问，`gopsutil` v4.26.2 的 Darwin 解析器将拒绝信息当作数据行，导致 `internal/monitor` 初始化 panic，影响 `machine` 和 `service`；其余 11 个测试包通过。该观察只适用于该受限运行环境，不能推断为所有 macOS 环境都有问题，也不能据此判断 Linux 回归；应运行上述 Linux 测试单独判断。

工作流使用固定版本 `actionlint` 检查 YAML 和 Actions 表达式。面板同步选择 `internal/panel`、`internal/controlplane`、`internal/service`；配置或多实例选择 `internal/config` 和 service；协议、路由和出站选择 `internal/model` 与两个 `internal/kernel` 包；流量、限速、设备跟踪分别加上 `internal/traffic`、`internal/limiter`、`internal/tracker` 及 service。上述选择用于快速迭代，提交前仍运行完整门禁；变更并发路径时尤其需要 race。不要仅靠跨架构编译宣称运行时已验证。

CI 的 `govulncheck` 单独记录依赖公告。发现可达符号时，日志和运行摘要显示警告。扫描器或公告数据库失败时，该任务显示失败。处理公告时记录受影响模块、版本、可达路径和修复方案，由维护者审查后单独更新依赖。Go 标准库和依赖结果都受目标平台及公告库更新时间影响。

## 常见问题

- `go: go.mod requires go >= 1.26`：检查 `go version`、PATH 与 `GOTOOLCHAIN`；不要降低模块版本。`-race` 失败先检查 CGO 和本机 C 编译器。
- 受限 macOS 沙箱中若 `internal/machine` 或 `internal/service` 测试在 `gopsutil` 的 `parseNetstatLine` 中 panic，检查 `netstat` 是否被沙箱拒绝，并在隔离 Linux 环境复测；不要据此宣称 Linux 测试通过。
- 模块下载或校验失败：确认网络、代理和校验数据库可用，再重试；核对 `go.mod`/`go.sum` 未意外改动。
- 端口占用：修改隔离配置的节点/健康端口，检查是否已有本地进程；不要停止未知服务。配置目录或证书权限错误时使用用户可写的临时目录。
- 内核不支持协议或路由：确认 `kernel.type`、对应配置格式与编译标签；对照专题文档和具体内核测试。
- 配置变更后结果异常：检查配置验证错误、实例继承、路径冲突和配置监听日志；手动重启本地测试进程验证，避免把健康接口等同于业务成功。
