# Forge 跨系统迁移与恢复

## 1. 克隆源码

```bash
git clone https://github.com/dshanpi/Forge.git
cd Forge
git status
```

仓库不包含运行数据库、凭据、模型会话、固件、证据大文件、依赖缓存和编译产物。需要保留历史运行数据时，另外备份旧系统的 Forge App Data 目录，并作为敏感数据离线保存。

## 2. 安装工具链

已验证的开发环境：

- Go 1.21（当前验证版本 1.21.6）；
- Node.js 20（当前验证版本 20.20.2）和 npm 10；
- Rust/Cargo stable；
- Git；
- Linux Tauri 2 所需 WebKitGTK/GTK 开发包；
- 可选 Codex CLI 与 Claude Code CLI；
- Windows 打包需要 Windows 10/11 构建机和签名环境。

安装依赖：

```bash
npm --prefix frontend ci
go mod download
cargo fetch --manifest-path desktop/Cargo.toml
```

## 3. 安装仓库 Skill

将 `skills/forge-development` 复制或链接到新系统的 Codex skills 目录。例如：

```bash
mkdir -p "${CODEX_HOME:-$HOME/.codex}/skills"
ln -s "$PWD/skills/forge-development" "${CODEX_HOME:-$HOME/.codex}/skills/forge-development"
```

重新启动 Codex 后使用 `$forge-development`。

## 4. 配置真实 AI Provider

Forge 优先从 `PATH` 发现 `codex` 与 `claude`。无法发现时显式配置：

```bash
export FORGE_CODEX_BIN=/absolute/path/to/codex
export FORGE_CLAUDE_BIN=/absolute/path/to/claude
```

分别在新系统完成 Provider 登录。只检查登录状态，不要把 Token 输出到日志或写入仓库。未配置真实 Provider时仍可使用名称带 `-sim` 的模拟 Provider，但模拟结果不能作为权威验收证据。

## 5. 验证源码

```bash
go test -race ./...
go vet ./...
npm --prefix frontend run typecheck
npm --prefix frontend run build
npm --prefix frontend audit --audit-level=high
cargo test --manifest-path desktop/Cargo.toml
cargo check --manifest-path desktop/Cargo.toml
git diff --check
```

构建 Linux App：

```bash
./scripts/build-sidecar.sh
npm --prefix frontend run desktop:build -- --bundles deb
```

## 6. 恢复运行数据（可选）

完全退出 Forge 后，将离线备份恢复到新的 App Data 目录。先保留原备份副本，再启动 Forge。恢复后检查：

1. SQLite 能打开且事件序列连续；
2. 旧 Worker 被正确标为 `orphaned/recovery_required`；
3. 未释放租约得到安全处理；
4. 不会自动重放烧录、电源或正式发布动作；
5. 项目 Git 仓库、SDK Host、板卡和 Runner 地址按新系统重新绑定。

## 7. LYNX 集成边界

LYNX 不随 Forge 源码迁移，也不由 Forge 启停。先在新系统单独安装和配置 LYNX，再通过回环 MCP 地址注册 Runner。不得把 LYNX 源码复制进本仓库。

## 当前未完成项

- DocsAgent 仍为模拟 Provider；
- 真实 LYNX Runner、开发板、编译、烧录和 HIL 需要在目标环境重新验证；
- Windows MSI/NSIS、代码签名和干净系统安装测试尚未完成；
- 正式文档发布与正式 Release 必须经过用户审批。
