# RecordTree

[English](README.md) · [快速开始](#快速开始) · [命令行](#命令行) · [文档](#文档)

RecordTree 把 Record Tree 的 Excel 导出变成一个保存在自己电脑上、可以搜索的资料库，并通过 MEGAcmd 下载你选中的 MEGA 文件。它是一个同时包含 WebUI 和 CLI 的程序，也提供 Docker 镜像。

RecordTree 不抓取任何网站，也不保存 MEGA 凭据，登录状态只由 MEGAcmd 管理。

## 工作方式

![Excel 导出导入 RecordTree，在其中搜索，再通过 MEGAcmd 下载](docs/images/how-it-works.svg)

1. **导入** Excel 导出。资料库会与表格保持一致；以后导入新的导出时，每个链接的下载状态都会保留。如果一次导入会移除超过 10% 的记录，程序会先询问你。
2. **搜索**记录，可以按标题、演员、平台、配信日期或下载状态查找。每条记录都会显示已经下载了多少个链接。
3. **下载**单个链接、指定的文件类型，或某位演员最新的记录。开始下载前会检查 MEGA 登录状态和磁盘剩余空间；中断的下载可以从未完成的文件继续。

## 快速开始

| 运行方式 | 需要准备 | MEGAcmd |
| --- | --- | --- |
| [Docker](#docker) | Docker 和 Compose（镜像仅支持 `linux/amd64`） | 已包含 |
| [Windows](#windows) | Go 1.27 或更高版本、Node.js 24 | 需自行安装 |
| [Linux](#linux) | Go 1.27 或更高版本、Node.js 24、`make` | 需自行安装 |

### Docker

> [!WARNING]
> WebUI 没有登录功能，而 Compose 文件会在主机的所有网络接口上发布端口。任何能访问 7647 端口的人都能控制资料库和 MEGA 账号。如果只允许本机访问，请在启动服务前[把端口绑定到 `127.0.0.1`](docs/user-guide/docker.md#open-the-webui)。

在一个空目录中下载 [`docker-compose.yml`](docker-compose.yml)：

```bash
curl -fsSLO https://raw.githubusercontent.com/yexca/recordtree/main/docker-compose.yml
```

启动已发布的镜像：

```bash
docker compose up -d
```

镜像标签、时区、更新和远程访问的说明见 [Docker 部署](docs/user-guide/docker.md)。

### Windows

在仓库的克隆目录中，构建 `recordtree.exe` 并创建配置和数据库：

```bat
run-install.bat
```

启动 WebUI：

```powershell
.\recordtree.exe serve
```

### Linux

在仓库的克隆目录中运行：

```bash
make build
./recordtree init
./recordtree serve
```

### 第一次下载

打开 <http://127.0.0.1:7647>，然后：

1. 在 **Settings > MEGAcmd** 中登录 MEGA。
2. 在 **Import** 中上传 Excel 导出。
3. 在 **Records** 中打开一条记录，勾选需要的链接，然后点击 **Download**。

文件会保存到 `downloads/` 下按演员和记录划分的文件夹中。各个页面的说明见 [WebUI 使用指南](docs/user-guide/webui.md)；如果某一步失败，请查看[故障排查](docs/user-guide/troubleshooting.md)。

## 命令行

CLI 和 WebUI 使用同一个资料库：

```bash
recordtree import "D:/exports/recordtree-export.xlsx"
recordtree search-title ASMR
recordtree info 123
recordtree download 123 --types mp4,m4a
recordtree download --actor 12 --count 5
recordtree doctor
```

`doctor` 会检查配置、MEGAcmd 和 MEGA 登录状态。全部命令见 [CLI 使用指南](docs/user-guide/cli.md)，在容器中运行命令的方法见 [Docker 部署](docs/user-guide/docker.md#import-from-the-shell)。

## 你的数据

所有数据都保存在三个文件夹中，它们位于运行 RecordTree 的目录，或 Compose 文件所在的目录：

| 文件夹 | 内容 |
| --- | --- |
| `config/` | 数据库、设置、日志和备份。使用 Docker 时还包括 MEGAcmd 登录会话。 |
| `downloads/` | 下载的文件 |
| `cache/` | 通过 WebUI 上传的表格 |

请像保护密码一样保护 `config/`：使用 Docker 时，其中的会话可以直接访问你的 MEGA 账号。导入大型表格前请先[备份](docs/user-guide/troubleshooting.md#backups)。

## 文档

- **使用：**[WebUI](docs/user-guide/webui.md)、[CLI](docs/user-guide/cli.md)、[Docker](docs/user-guide/docker.md)、[故障排查](docs/user-guide/troubleshooting.md)
- **了解和修改：**[架构](docs/maintainer-guide/architecture.md)、[数据契约](docs/maintainer-guide/data-contract.md)、[测试](docs/maintainer-guide/testing.md)、[本地开发](docs/development/local.md)

[文档索引](docs/README.md)还列出了发行说明和设计文档。文档正文为英文。

## 开发

程序使用 Go 编写，WebUI 使用 TypeScript 和 React 编写。构建并运行测试：

```bash
make build
make go-test
```

如果想在没有导出文件和 MEGA 账号的情况下试用 WebUI，可以启动由虚构记录组成的[演示资料库](docs/development/local.md#demo-library)：

```bash
go run ./scripts/seed-demo --serve
```

不要提交真实导出、数据库、下载文件、MEGA 链接或凭据。私有测试资料的存放位置见[测试指南](docs/maintainer-guide/testing.md#fixture-principles)。

## 许可证

RecordTree 使用 GNU Affero General Public License 第 3 版（仅限此版本，`AGPL-3.0-only`）。完整条款见 [LICENSE](LICENSE)。
