# ThingsPanel OpenEVSE 本地只读接入插件（P034）

适用于 OpenEVSE WiFi 稳定版 4.1.9+，读取设备自有的 `/config` 和 `/ws`，显示充电状态、功率、电流、能量与会话时间。插件独立于 P001 通用 HTTP GET 轮询：原生 WebSocket 推送完整状态、增量合并、持续会话和断线重连，使用 WiFi 模块序列的散列作为稳定身份。**只读免费基础能力；不支持启停、调电流、claims、RAPI、相切换、RFID采集或自动控制。** 不涉及真机控制。

## 配置

ThingsPanel Connector Kit `service-go` (commit 432df3714ec7e8718b458be5a1629ce65c58633a)，SDK v1.1.0。管理员按官方签名目录安装服务接入插件，租户填写本地设备 `host`、`transport` (ws/wss)、可选 `port` (80/443)、`user`/`password` (HTTP Basic，需同时填写)、超时 (5–120 秒，默认 75)、最短上报周期 (1–3600 秒，默认 10)。优先 wss（校验证书、无跳过验证）；明文 ws 仅允许隔离可信设备网。设备主机不允许 URL/路径或重定向。管理员设置 `OPENEVSE_ALLOWED_CIDRS` 为批准的精确本地设备网段，例如实际设备的 /32，拒绝 /0、链路本地、组播、未指定 IP 和混合安全/不安全 DNS。禁止用真实设备凭据测试或将其放进日志、仓库、安装清单。

租户设备接入凭据和 ThingsPanel 运行身份分离：平台注入 `CONNECTOR_SERVICE_IDENTIFIER=openevse-local`、唯一 `CONNECTOR_INSTANCE_ID`、`THINGSPANEL_BACKEND_URL`、`TP_PLUGIN_RUNTIME_TOKEN`（或 SDK 认可的只读文件）、`TP_MQTT_BROKER`；设备 MQTT username 来自绑定记录。发现结果仅包含散列后的原始设备号，不返回用户、密码或序列。绑定使用 `protocol_config.remote_id` 和 `protocol_config.device_number`（与发现号完全一致）；平台可能生成 `svc-...` 命名空间号，独立保留为 `platform_device_number`，不替换原始设备号。不同租户/接入点使用平台独立设备 ID 和 MQTT 凭据。

建立 WS 后从全量状态建立新快照；增量覆盖已出现字段，缺失字段不凭空填零，显式 null 清除可选字段。状态和车辆连接字段必须合法；未知、坏帧、断开或改变 WiFi 序列导致不上报测量并尝试离线状态。重连清空旧快照，指数退避，只有合法新状态才恢复在线。心跳唯一写入是 WS `{"ping":1}` 保活（不是控制），其 `pong` 可确认连通。SDK 对账负责绑定、凭据更新、解绑取消工作流，授权失败会清理绑定。128 个绑定/实例，发现并发上限 8。

## 字段

| 字段 | 类型/单位 | 来源及转换 |
|---|---|---|
| current_a | 数值 A | amp mA / 1000 |
| voltage_v | 数值 V | voltage |
| power_w | 数值 W | power（固件自身计算） |
| pilot_a | 数值 A | pilot |
| elapsed_s | 数值 s | elapsed |
| session_energy_kwh | 数值 kWh | session_energy Wh / 1000 |
| total_energy_kwh | 数值 kWh | total_energy |
| state | 整数 | 1–4、5–11故障、254 sleep、255 disabled |
| charger_status | 字符串 | status(active/disabled/none/unknown) |
| vehicle_connected | 整数 0/1 | vehicle |
| manual_override | 整数 0/1 | manual_override（状态，只读） |
| observed_at | 字符串/RFC3339 | 本插件收到状态的 UTC 时间，不是原厂时间戳 |

向设备 MQTT 凭据对应 `devices/telemetry` 上报扁平字段和时间，`devices/status/<设备ID>` 0/1 标记离线/在线。示例字段表见 examples/thing-model.json（首版物模型初始化参数；真实平台导入尚未验收）。

## 构建、验证与安装

```bash
go mod verify
go test -race -v ./...
go vet ./...
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o /tmp/openevse-amd64 .
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o /tmp/openevse-arm64 .
# 仅隔离环境构建；无需镜像仓库认证，不执行 push。
docker build -t openevse-local:lab .
# 单进程无平台依赖的表单和健康检查（仅回环监听）。
CONNECTOR_SERVICE_IDENTIFIER=openevse-local CONNECTOR_INSTANCE_ID=local-demo \
  CONNECTOR_LISTEN_ADDR=127.0.0.1:9001 OPENEVSE_ALLOWED_CIDRS=127.0.0.1/32 go run .
curl http://127.0.0.1:9001/health
```

安装清单 `device-connector.yaml`、`plugin-catalog-entry.example.json` 只含占位镜像 ID 和文档网段；发布前需实际构建镜像摘要、适用架构、签名与许可证审批。按官方 Installer 签名目录流程安装，不能把本地 image ID 当真实仓库摘要。实测清单详见 docs/acceptance.md。**目前代码和离线/模拟 MQTT 测试通过；ThingsPanel 独立 v1.4.10 全链路、真机、市场正式发布均未验证。**

来源、查重、权利风险见 docs/sources-and-dedup.md 与 licenses/README.md。

## 1.0.1 原版目录兼容性测试候选（非正式发布）

仅测试独立分支，不改变已审批 1.0.0 镜像或正式目录。按原版打包器要求使用 UID/GID 65534:65534，运营方必须显式填写 OPENEVSE_ALLOWED_CIDRS 精确批准的设备目标 CIDR，无默认值、拒绝 /0，未配置时不启动托管插件。隔离实验台经官方 API 显式提供 fixture CIDR，非生产默认配置。Go 业务源代码不变。正式目录白名单扩展、签名与平台发布须另行验证。
