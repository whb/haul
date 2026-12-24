# XL-TMS（Haul）车队管理系统

面向物流配送的车队调度与运输管理系统（页面品牌：祥龙物流）。后端使用 Go（`net/http` + `html/template`），前端使用本地 htmx 与服务端 HTML 片段交互，数据持久化到 SQLite（`modernc.org/sqlite`），实时地图使用高德地图 JS API v2。

## 核心功能

- **实时调度**（`/dashboard`）：高德地图展示车辆位置、路线与站点折线；左侧车队列表支持状态筛选与搜索；右侧车辆详情支持发送消息、标记站点送达、重新规划线路，并与地图车辆选中联动。
- **车队管理**（`/fleet`）：车辆增删改查、关键词/状态/司机/线路筛选、分页、详情弹窗编辑；删除车辆默认解除关联线路绑定并保留线路与站点（接口另支持 `mode=block` 拒绝删除、`mode=cascade` 级联删除）。
- **线路管理**（`/routes`）：线路增删改查、车辆绑定与筛选分页、站点时间线详情；编辑后同步车辆绑定与到达时间，删除线路时清理所属站点并解除车辆引用。
- **车辆轨迹**（`/tracks`）：导入 `.xlsx` / `.xls` 轨迹文件（支持多文件上传和服务器目录批量导入，按文件魔数兼容伪 `.xlsx` 的 OLE2 格式），支持轨迹回放、起终点与里程统计、导出 `.xlsx` / `.csv`。
- **轨迹清洗**（`/cleaning`）：异常点（往返漂移、位移跳变、里程表倒流、时间为空等）清洗、清洗前后地图对比与异常段分析；服务启动时自动为未清洗或清洗版本过旧的轨迹补算清洗结果，原始轨迹保留不覆盖。
- **辅助模块**：司机名册（`/drivers`）、按线路查看配送站点（`/stops`）、告警处理（`/alerts`）、运营与线路表现概览（`/analytics`）。

## 安装与运行

### 环境要求

- Go `1.26+`（`go.mod` 声明 `go 1.26.0`）。
- 无需单独安装数据库服务，SQLite 数据库文件在首次启动时自动建表；若车辆表为空会自动写入演示数据（司机、车辆、线路、站点、告警等）。

### 从源码运行

请在**项目根目录**执行（模板与静态文件按相对路径 `templates/`、`static/` 加载）：

```bash
go mod download
go run . -addr :8080 -data data/haul.db
```

默认参数下也可直接运行 `go run ./`，启动后访问 `http://localhost:8080`。

### 编译与直接运行

```bash
# Windows
go build -o haul.exe .
./haul.exe -addr :8080 -data data/haul.db

# Linux / macOS
go build -o haul .
./haul -addr :8080 -data data/haul.db
```

| 启动参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-addr` | `:8080` | HTTP 监听地址 |
| `-data` | `data/haul.db` | SQLite 数据库文件路径，所在目录不存在时自动创建 |

## 常用命令

```bash
go build -o haul.exe .                        # 构建可执行文件
go test ./internal/handlers ./internal/geo    # 运行接口/CRUD 与地理坐标测试
go test ./internal/track -run 'TestClean|TestSummarize'  # 运行轨迹清洗与汇总测试
go vet ./internal/...                         # 静态检查
```

> 注意：`go test ./...` 中的 `internal/track.TestParseBothFormats` 硬编码读取本机目录 `C:/code/haul/track 2026.01.01-2026.01.07` 下的样本轨迹文件，没有该目录时该测试会失败，属于外部测试数据依赖。

## 必要配置说明

- **高德地图密钥**：在 `templates/layouts/base.html` 中配置 JS API v2 的 `key`（脚本地址参数）和 `securityJsCode`（`window._AMapSecurityConfig`）。部署或对外使用时建议替换为自有有效密钥，并确保客户端网络可访问 `https://webapi.amap.com` 与高德字体/静态资源。地图脚本加载失败时页面显示降级提示，列表和表单等非地图操作仍可用。
- **数据库与持久化**：车辆、司机、线路、站点、告警、消息及导入的轨迹点/清洗点都保存在 `-data` 指定的同一个 SQLite 文件中。迁移逻辑为幂等建表和增量补列，重启不会清空已有数据；导入大量轨迹后数据库文件会明显增大。
- **轨迹坐标**：库内轨迹点按 WGS-84 保存，地图展示时由服务端转换为 GCJ-02（高德坐标系）。
- **回放显示偏好**：系统设置页中的白天时段、超速阈值保存在浏览器 `localStorage`，用于轨迹页的时间-速度图展示；保存设置接口本身仅返回提示。

## 目录结构简览

- `main.go`：程序入口（参数解析、数据库打开与种子数据、清洗补算、模板初始化、HTTP 服务启动）。
- `internal/`：`server`（路由注册）、`handlers`（页面、片段、CRUD 与轨迹接口及服务逻辑）、`models`（数据模型）、`db`（建库迁移与种子）、`track`（轨迹解析与清洗）、`geo`（坐标转换）。
- `templates/`、`static/`：Go 模板页面/片段与前端 JS、CSS、本地 htmx 资源。
