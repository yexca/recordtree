# RecordTree

RecordTree 是一个本地优先的 Record Tree 元数据管理和下载工具。它可以把 Record Tree 的 Excel 导出导入 SQLite，支持搜索记录，并通过 MEGAcmd 下载选中的 MEGA 链接。它是一个同时包含 CLI 和 WebUI 的程序，也提供 Docker 镜像。

本工具不抓取远程来源，也不保存 MEGA 凭据。MEGA 登录状态由 MEGAcmd 自行管理。

## 功能

- 导入 Record Tree 的 Excel 导出；每次导入都会让资料库与表格保持一致，并保留下载状态。
- 按演员、标题、来源、日期范围和下载状态搜索。
- 查看记录组、活动链接和下载状态。
- 通过 MEGAcmd 下载链接。
- 支持 CLI 和 WebUI。

## 快速开始

### Docker WebUI

在一个空目录中下载 [`docker-compose.yml`](docker-compose.yml)，然后启动已发布的镜像。镜像标签、时区和数据目录的说明见 [Docker 部署](docs/user-guide/docker.md)。

WebUI 没有登录功能，而 Compose 文件会在主机的所有网络接口上发布端口，因此任何能访问该端口的人都能控制资料库和 MEGA 账号。如果只允许本机访问，请[把端口绑定到 `127.0.0.1`](docs/user-guide/docker.md#open-the-webui)。

```bash
curl -fsSLO https://raw.githubusercontent.com/yexca/recordtree/main/docker-compose.yml
docker compose up -d
docker compose exec recordtree-web mega-login
docker compose exec recordtree-web recordtree doctor
```

打开：

```text
http://127.0.0.1:7647
```

### Windows

安装 Go 1.27 或更高版本以及 Node.js 24，然后在仓库的克隆目录中运行：

```bat
run-install.bat
```

它会构建内含 WebUI 的 `recordtree.exe`，并创建配置和数据库。下载功能还需要安装 MEGAcmd。

检查环境，然后在 <http://127.0.0.1:7647> 启动 WebUI：

```powershell
.\recordtree.exe doctor
.\recordtree.exe serve
```

其他命令以及在 Linux 上的构建方法见 [CLI 使用指南](docs/user-guide/cli.md)。

## 文档

- [文档索引](docs/README.md)
- [CLI 使用指南](docs/user-guide/cli.md)
- [WebUI 使用指南](docs/user-guide/webui.md)
- [Docker 部署](docs/user-guide/docker.md)
- [故障排查](docs/user-guide/troubleshooting.md)
- [架构](docs/maintainer-guide/architecture.md)
- [数据契约](docs/maintainer-guide/data-contract.md)
- [测试指南](docs/maintainer-guide/testing.md)

## 安全说明

- 不要提交真实导出、下载文件、MEGA 凭据或运行时数据库。
- 敏感的手动测试资料请放在 `real_test/`，该目录已被 Git 忽略。
- `config/` 保存数据库、日志；Docker WebUI 运行时还在 `config/mega` 中保存 MEGAcmd 登录会话。请把它当作敏感数据。

## 许可证

RecordTree 使用 GNU Affero General Public License 第 3 版（仅限此版本，`AGPL-3.0-only`）。完整条款见 [LICENSE](LICENSE)。

## 开发

程序使用 Go 编写，WebUI 使用 TypeScript 和 React 编写。构建并运行测试：

```bash
make build
make go-test
```

环境设置、WebUI 开发服务器和演示资料库的说明见[本地开发](docs/development/local.md)。
