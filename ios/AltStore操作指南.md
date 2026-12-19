# MPStripe iOS 侧载与后台保活指南（SideStore / AltStore / TrollStore）

## 一、iOS 免费后台保活方案说明
1. **TrollStore 巨魔商店（iOS 14.0–17.0 推荐）**：永久免签、零 7 天续签，支持完整系统级后台权限。
2. **SideStore / AltStore + 内置静音音频保活（iOS 15–18 全版本免费可用）**：
   - 免费个人 Apple ID 虽不含 `NetworkExtension` 权限，但允许使用 `UIBackgroundModes = audio`。
   - 本工程已内置 **「iOS 后台静音保活」** 开关（内存生成 1 秒静音 PCM 循环 + `MixWithOthers` 混音，不打断音乐/视频，通话中断后自动恢复），开启后锁屏也能保持本地聚合端口在线。
   - 推荐用 **SideStore**（AltStore 的免电脑分支），通过免费 Apple ID 即可在手机端自动续签。

## 二、免费云端编译 `MPStripe-iOS.ipa`（无需 Mac）
1. 在本仓库 GitHub 页面打开 **Actions → Build MPStripe Releases → Run workflow**。
2. 等待约 3–5 分钟，下载产物 **`MPStripe-iOS-ipa`** 并解压出 `MPStripe-iOS.ipa`。

## 三、通过 AltStore / SideStore 安装到 iPhone
1. Windows 安装苹果官网独立版 **iTunes** 与 **iCloud**（勿用微软商店版），并安装 **AltServer**。
2. 数据线连接 iPhone，在电脑端右键 AltServer → **Install AltStore**（或按 SideStore 官网步骤安装 SideStore）。
3. iPhone 打开 **设置 → 通用 → VPN 与设备管理** 信任个人开发者证书，并在 **设置 → 隐私与安全性 → 开发者模式** 开启开发者模式。
4. 将 `MPStripe-iOS.ipa` 传至 iPhone「文件」App，在 AltStore / SideStore 中点 **`+`** 导入安装。
5. 打开 **MPStripe**，确认顶部 **「iOS 后台静音保活」** 已开启，点 **「导入分享码」** 粘贴自己的 `mpstripe://...` 配置并启动，随后在代理软件中连本地端口即可。
