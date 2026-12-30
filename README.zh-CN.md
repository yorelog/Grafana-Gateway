# grafana-gateway

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![CI](.github/workflows/ci.yml)](.github/workflows/ci.yml)

Grafana OSS 之上的团队增强网关：不修改grafana的情况下实现一些团队功能

**功能**

- **团队邀请**：管理员在 Grafana 自己的 **Add member** 弹窗里输入一个不存在的用户时，
  `保存` 变成 `邀请用户`，点击生成邀请链接；对方打开链接（没有账号就先设密码）即加入团队。
  包含邀请撤销与有效期。

**实现方式**

- **反向代理 + 只对团队页注入脚本**：网关未处理的请求原样转发给 Grafana（API、静态资源、
  WebSocket/SSE、Cookie、上传下载）；只在 `/org/teams/**` 页面尾部插入团队邀请脚本，用来给
  原生弹窗补一个入口。
- **可选托管 Grafana**：单容器模式下网关是 PID 1，负责启动 `/run.sh`、探测就绪、透传日志、
  优雅停止并上抛退出码。

Grafana 全程零改动，升级 Grafana 只需换镜像 tag。

## 面向谁

- **平台/SRE 团队**：一个 Grafana OSS 服务多个业务团队，成员还在手工加。
- **Grafana 管理员**：想提供邀请能力，但不想开 SMTP，也不想把 admin 接口暴露到网络。
- **团队负责人**：希望成员自助加入，而不是排队等管理员。
- **AI agent / 自动化**：稳定的 HTTP 接口、可机器读取的状态（含版本），以及写明
  不变量与边界的 `AGENTS.md`。

## 项目定位

Grafana OSS 有“团队”这个实体，但围绕团队的运营能力很少：成员只能由管理员在
**Add member** 里逐个挑人，没有邀请链接、没有自助加入，也看不到待接受的邀请。

本项目只做 **一件事：给 Grafana OSS 加上团队邀请**。
管理员在 **Add member** 里输入一个还没有账号的同事，*保存* 就地变成 **邀请用户**，
生成的链接被打开后（必要时先设密码）这个人就进了团队。写入全部走 Grafana 官方
HTTP 接口，Grafana 本身不做任何修改。

- 这是功能：团队邀请（邀请链接、未注册邮箱自助设密、接受即入队、撤销与有效期）。
- 这不是功能：反代与可选的 Grafana 托管。它们只是这个二进制的交付方式，并且保持通用
  ——凡网关不处理的请求一律原样转发给 Grafana。

## 特性

| | |
| --- | --- |
| 零侵入 | 成员写入走 Grafana 官方 HTTP 接口，RBAC 与缓存由 Grafana 自己维护。 |
| 不依赖 SMTP | 邀请是链接形式，无需邮件；未注册用户可以自助设密码。 |
| 向前兼容 | 注入脚本按表单名与控件文案定位，并在重渲染后自动校正；Grafana 改版时最坏退回原生添加流程。 |
| 单二进制 | 纯 Go（无 cgo）静态构建，直接打进现有 Grafana 镜像。 |
| 数据库安全 | 只建自有表（`bfe_` 前缀）、首次使用时惰性创建、`busy_timeout` 保护、不改 `journal_mode`。 |

## 架构

```
                    ┌────────────────────────────────────────────┐
   :3333  ───────▶  │ cmd/grafana-gateway → internal/app          │
                    │   config → store → grafana → invites        │
                    │   gateway（路由、中间件、反代、模板）         │
                    │   supervisor（可选子进程托管）               │
                    └────────────────────────────────────────────┘
                                    │
                        ┌───────────┴───────────┐
                        │  /__bfe/invite/**     │ 网关自己处理
                        │  /org/teams/** (HTML) │ 反代 + 注入
                        │  其余全部              │ 原样反代
                        └───────────┬───────────┘
                                    ▼
                            Grafana :3000
```

| 包 | 职责 |
| --- | --- |
| `cmd/grafana-gateway` | 入口：命令行参数、信号处理、退出码 |
| `internal/app` | 依赖装配、HTTP Server、生命周期 |
| `internal/config` | 环境变量解析与校验 |
| `internal/gateway` | 路由、就绪中间件、反向代理、HTML 注入、页面模板 |
| `internal/invites` | 邀请领域规则：创建/列表/撤销/接受、权限判断、视图组装 |
| `internal/store` | sqlite：自有邀请表 + Grafana 表只读查询 |
| `internal/grafana` | Grafana HTTP 客户端（身份、权限、组织、团队、用户） |
| `internal/setup` | 可选的首启管理员改密（默认关闭） |
| `internal/supervisor` | 子进程托管、就绪探测、日志透传 |
| `internal/buildinfo` | 链接期注入的版本信息 |

依赖方向单向：`cmd → app → gateway → invites → {store, grafana}`；`store`、`grafana`
不认识 HTTP，依赖全部通过构造函数注入，测试用替身，不需要真实 Grafana。

## 快速开始

`grafana-gateway/Dockerfile` 从源码构建网关，并打进 **官方 Grafana 镜像**
（`grafana/grafana:13.4.1`）。`Docker` workflow（`.github/workflows/docker.yml`）
在每次推送时构建镜像并推送到 GHCR：

```bash
# 1) 构建镜像（网关在 builder 阶段编译）
docker build -t grafana-gateway:latest .

# 2) 运行（网关 PID 1，Grafana 为子进程）
docker run -d --name grafana-gateway -p 3333:3333 \
  -e GF_SECURITY_ADMIN_PASSWORD=change-me \
  -v grafana-data:/var/lib/grafana grafana-gateway:latest
```

浏览器打开 `http://localhost:3333`。容器内 Grafana 监听 `127.0.0.1:3000`，不对外暴露。

CI 发布到 `ghcr.io/<owner>/<repo>:<tag>`（分支、semver tag 或 sha）。上一级目录的
`Dockerfile` 保留给“内网基础镜像 + 预装 MySQL 数据源插件”的部署使用。

两种拓扑（同一镜像）：

| 拓扑 | 做法 | 说明 |
| --- | --- | --- |
| 单容器（默认） | 直接启动镜像（`BFE_GATEWAY_START_GRAFANA=true`） | 网关托管 Grafana 并反代 `127.0.0.1:3000`，只需重启一个单元 |
| 分离部署 | `--entrypoint /usr/local/bin/grafana-gateway`，`BFE_GATEWAY_START_GRAFANA=false`，`BFE_GATEWAY_UPSTREAM=http://grafana:3000` | Grafana 与网关各自重启；两者需共享 `grafana.db` 卷 |

## 配置

全部通过环境变量。`BFE_GATEWAY_*` 配网关本身，`BFE_INVITE_*` 配邀请功能。

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `BFE_GATEWAY_LISTEN` | `:3333` | 监听地址 |
| `BFE_GATEWAY_UPSTREAM` | `http://127.0.0.1:3000` | Grafana 地址 |
| `BFE_GATEWAY_GF_SUB_PATH` | 空 | Grafana 配了 `serve_from_sub_path` 时填写（如 `/grafana`） |
| `BFE_GATEWAY_START_GRAFANA` | `false`（镜像内 `true`） | 是否托管 Grafana 子进程 |
| `BFE_GATEWAY_GRAFANA_CMD` | `/run.sh` | 托管时的启动命令 |
| `BFE_GATEWAY_GRAFANA_READY_TIMEOUT` | `120s` | 等待就绪上限，超时后未就绪返回 502 |
| `BFE_GATEWAY_GRAFANA_LOG_PREFIX` | 空 | 非空时给每行 Grafana 日志加前缀 |
| `BFE_GATEWAY_ADMIN_AUTH` | `auto` | 管理员接口认证：`auto`（会话优先、Basic 兜底）/`session`/`basic` |
| `BFE_INVITE_DB` | `/var/lib/grafana/grafana.db` | sqlite 路径 |
| `BFE_INVITE_ORG_ID` | `1` | 目标组织 |
| `BFE_INVITE_TTL` | `168h` | 邀请有效期 |
| `BFE_INVITE_PUBLIC_URL` | 空 | 邀请链接前缀，留空按请求 Host 推导 |
| `BFE_INVITE_ADMIN_USER` / `BFE_INVITE_ADMIN_PASSWORD` | `GF_SECURITY_ADMIN_*`，再回退 `admin/admin` | 调用管理员接口的凭据 |
| `BFE_INVITE_PASSWORD_SETUP` | `false` | 是否启用首启改密引导 |

## HTTP 接口

| 接口 | 用途 |
| --- | --- |
| `GET /__bfe/invite/api/status` | 网关状态（恒 200），含托管进程状态与版本信息 |
| `GET /__bfe/invite/api/me` | 当前用户及其待接受邀请 |
| `GET /__bfe/invite/api/teams/{uid}/invites` | 团队待接受邀请 |
| `POST /__bfe/invite/api/teams/{uid}/invites` | 创建邀请（`{"email": "..."}`），同团队同邮箱幂等 |
| `POST /__bfe/invite/api/invites/{code}/revoke` | 撤销邀请 |
| `POST /__bfe/invite/api/invites/{code}/accept` | 以当前登录用户接受（邮箱必须一致） |
| `GET /__bfe/invite/{code}` | 接受页：已有账号→登录入口；无账号→设置密码表单 |
| `POST /__bfe/invite/{code}/signup` | 建号、入组织、入团队后跳登录 |
| `GET`、`POST /__bfe/invite/setup` | 可选的首启改密（默认关闭） |

其余请求一律透明反代给 Grafana。

## 可以提什么

这个网关只有 **一个功能：团队邀请**。只要能让这条流程更好，都欢迎提：

- **邀请机制**：批量邀请、到期前提醒、邀请审计、接受时预设团队角色、一次邀请多个团队。
- **接受流程**：未注册邮箱自助建号、团队或邀请失效时的提示、接受页文案。
- **注入与兼容**：Grafana 升级、语言切换、主题变化后 *邀请用户* 入口仍然可用。
- **交付方式**：反代 vs 托管 Grafana、单容器 vs 拆分部署。

不在范围（不是遗漏，是设计如此）：其它团队能力（批量移除成员、成员导出、团队模板、
团队通知、定时任务）、fork Grafana 或改前端产物、仪表盘/告警/数据源，以及发送邀请邮件
（本项目不依赖 SMTP）。

怎么提：开一个 [feature request](.github/ISSUE_TEMPLATE/feature_request.md)
说明你今天做不了的邀请流程，或先看 [ROADMAP.md](ROADMAP.md)。

## 面向 agent

`AGENTS.md` 写明了稳定接口、不变量与对自动化的约束。常用入口：
`GET /__bfe/invite/api/status`（健康状态 + 构建信息）、
`GET|POST /__bfe/invite/api/teams/{uid}/invites`、
`POST /__bfe/invite/{code}/signup`。成员写入一律走 Grafana 官方接口，RBAC 与缓存由
Grafana 自己维护。

## 邀请流程

1. 管理员打开团队 **成员** 页，点 **Add member**；
2. 输入一个不存在的用户，`保存` 变成 `邀请用户`，点击后网关在 `bfe_team_invite` 落一条记录并返回链接；
3. 受邀人打开链接：已有账号则登录后接受；没有账号则设置密码，网关依次调用
   `POST /api/admin/users`、`POST /api/orgs/{id}/users`、`POST /api/teams/{uid}/members`；
4. 邀请标记为已接受，受邀人回到团队页。

## 开发

```bash
make            # fmt + vet + test + build
make test       # go test -race ./...
make lint       # golangci-lint（可选）
make build      # 生成 dist/grafana-gateway（linux/amd64 静态）
make docker     # 构建绑定 Grafana 的镜像
```

测试使用 `httptest` 假 Grafana + 临时 sqlite，不需要真实 Grafana 运行。

## 兼容性说明

- **Grafana 13.x 登录接口只接受 JSON**（`{"user","password"}`），表单编码会返回
  `400 form-auth.invalid`；网关用 JSON 登录换会话 cookie，失败再回退 Basic。
- 注入脚本只从 URL 取团队 uid，锚点用 `form[name="addPermission"]` 与用户选择器文案，不依赖 Grafana 内部组件结构。
- 管理员密码在 Grafana 内改过之后，需要同步更新 `BFE_INVITE_ADMIN_PASSWORD`（或
  `GF_SECURITY_ADMIN_PASSWORD`）；网关不再把密码缓存进数据库。
- 自建表仅 `bfe_team_invite`、`bfe_gateway_config`；Postgres 后端未验证。

## 故障排查

| 现象 | 排查 |
| --- | --- |
| 停留在“正在启动”页 | 正常：首启在跑数据库迁移（约 1 分钟），日志可见 `logger=migrator` |
| 邀请按钮不出现 | 确认走的是 3333，路径为 `/org/teams/edit/...`，输入的是不存在的用户；确认 `team-invites.js` 返回 200 |
| 创建邀请 403 | 当前账号缺该团队的 `teams.permissions:write` |
| 接受邀请 `team_join_failed` | 管理员凭据缺失或过期（改过密码未同步环境变量） |
| 看不到 Grafana 日志 | 分离部署模式下网关不托管 Grafana，需查看 Grafana 容器日志 |

## License

[MIT](LICENSE)
