# MPStripe

跨平台用户态多路径单连接带宽聚合隧道（Windows / Android / iOS / Linux），支持把单条 TCP 连接拆片并按实时 RTT 与拥塞窗口（`cwnd`）并行分流到多条入口线路，在服务端重组还原，实现类 MPTCP 的单连接多路叠加加速。

## 核心特性
- **真单连接分片聚合**：首 2 片走最低 RTT 路径（零首包抖动），大流量自动按多路拥塞比例并行分片，350ms 尾包跨路救援防单路限速卡顿。
- **零隐私预置**：所有客户端默认完全空白，不内置任何服务器 IP、端口或密钥，支持 `mpstripe://` 分享码跨端一键导入/导出。
- **动态自由改复用路数**：网页控制台内勾选开关即可随时切换 1 / 2 / 3 / N 路并热重载，实时查看各路 RTT、`cwnd` 与分摊占比。
- **全平台原生体验**：
  - **Windows**：单文件无黑框 `.exe`，内置网页控制台与注册表一键「开机自启」。
  - **Android**：独立 `.apk`，不占用系统 VPN 槽位（可与 FlClash / Clash Meta 共存），前台通知常驻保活。
  - **iOS**：内置 `WKWebView` 控制台 + 免费 **静音音频后台保活**（`UIBackgroundModes: audio` + `MixWithOthers` 不打断其他 App 声音），支持 SideStore / AltStore / TrollStore 侧载。

## 目录结构
- `pkg/proto`：加密握手（48B PSK-HMAC + AES-128-GCM）、乱序重组缓冲、单连接多路调度与尾包救援。
- `pkg/client` / `pkg/manager` / `pkg/webui`：多路客户端、热重载配置管理与移动端自适应暗色控制台。
- `cmd/mpstripe-gui`：Windows / Android 控制台主程序（含 Windows 开机自启）。
- `cmd/mptcp-relay`：Linux 服务端（支持零延迟 48B 窥探复用现有端口）。
- `android/`：Android 原生壳（WebView + 前台 Service + 图标资源）。
- `ios/`：iOS SwiftUI 壳（静音后台保活 + XcodeGen 配置 + [AltStore/SideStore 指南](ios/AltStore操作指南.md)）。

## 快速开始
1. 在 GitHub **Actions** 中运行 `Build MPStripe Releases` 自动构建 `MPStripe-Windows.exe` 与 `MPStripe-iOS.ipa`。
2. 打开客户端控制台（`http://127.0.0.1:28080`），点击 **「导入分享码」** 或手动填入 PSK、入口线路与本地端口映射。
3. 在代理客户端（Clash Verge / FlClash / Shadowrocket）中将节点指向本地监听端口（如 `127.0.0.1:18001`）或直接使用本地 SOCKS5（`127.0.0.1:10808`）。
