# SSH Tunnel

把远程服务器上**只监听 localhost 的端口**，通过加密的 SSH 连接映射到本机或手机上访问，不需要把端口暴露到公网。

一套 Go 引擎和一套 Web 界面，三种形态：

| 形态 | 说明 | 状态 |
|---|---|---|
| Windows 托盘应用（Wails v3 + WebView2） | 关窗口最小化到托盘，可开机自启 | 已在真实窗口里做过端到端验证 |
| 无界面服务端（HTTP + SSE） | 自己用浏览器访问，也用于开发和调试 | 有测试覆盖 |
| Android 应用（Kotlin WebView 壳 + gomobile） | 前台服务保持隧道，通知栏显示状态 | 已能构建出 APK，**还没有在真机上运行验证** |

## 功能

- **多服务器、多隧道**：每台服务器一条 SSH 会话，被它的所有隧道共用；支持本地端口转发（等同 `ssh -L`）和 SOCKS5（无认证，仅 CONNECT）。
- **自动重连**：网络错误按 1 秒起、翻倍到 60 秒的上限重试（带随机抖动），会话稳定 2 分钟后重置；网络切换（换 Wi-Fi、断网再连）立即触发重连。重连期间本地监听端口保持不变，新的本地连接最多等 3 秒让会话恢复。
- **保活**：每隔一段时间发送 OpenSSH 风格的保活请求（`keepalive@openssh.com`），默认 20 秒一次、5 秒超时、连续 3 次无响应就判定连接失效并重连。界面上显示往返延迟。
- **密码或私钥登录**：私钥可以直接粘贴，也可以从本地文件导入——Windows 弹出系统的文件对话框并默认定位到用户目录的 `.ssh`（没有这个目录时就定位到用户目录），Android 用系统文件选择器，浏览器里用普通的文件选择框。私钥的内容会读进来保存在配置里，之后不再依赖那个文件。填错的私钥当场指出来（填成了公钥、PuTTY 的 `.ppk`、口令不对……），带口令的私钥会提示填写口令，有效之前不能保存。
- **主机指纹固定**：第一次连接时显示服务器的 `SHA256:` 指纹，确认后才发送密码或私钥；之后指纹变化会告警并停止连接，直到你确认更新。
- **状态一目了然**：服务器和它下面每条隧道的指示灯随真实状态变色——绿色正常，蓝色首次连接中，黄色断线重连中（闪烁），红色需要处理（认证失败、指纹变化、端口被占）。服务器断了，它下面的隧道不会继续显示绿色。
- **凭据加密保存**：Windows 用 DPAPI，Android 用 Keystore（AES-GCM）。
- **默认只监听 127.0.0.1**：映射出来的端口只在本机可达，不会变成新的公网入口；把隧道的监听地址改成 `0.0.0.0` 可以让局域网设备也能连（见下方安全说明）。
- **Windows**：关闭窗口收进托盘、开机自启（静默启动到托盘）。托盘图标左键显示主窗口，右键打开菜单：显示主窗口、每台服务器的隧道开关（在各自的子菜单里）、全部停止、重启、退出。
- **Android**：前台服务保持隧道运行，通知栏显示状态，网络切换时立即重连；可选“稳定模式”（熄屏时保持唤醒，减少掉线，更耗电）。
- 中文/英文界面，浅色/深色主题，日志和流量统计，单独开关每条隧道。

## 目录

```
engine/        与界面无关的引擎：SSH 拨号、保活与重连、端口转发、SOCKS5、配置、日志、JSON API
engine/mobile/ gomobile 绑定（给 Android 用）
web.go         把 ui/dist 嵌入可执行文件
ui/            React 19 + TypeScript + Vite + Tailwind 界面，三个形态共用
internal/
  winshell/      Windows 托盘壳（Wails）
  securestore/   凭据的静态加密（DPAPI）
  platform/      各平台的附加能力（打开链接、开机自启…）
  testsshd/      进程内的测试 SSH 服务器
  netmon/        轮询本机网络变化
  assets/        图标
cmd/
  windows/       Windows 托盘应用
  sshtunnel/     无界面服务端
  testsshd/      开发用的 SSH 服务器
  genicons/      生成图标
android/       Android 工程
scripts/       构建、验证和发布脚本
```

## 构建与运行

需要 Go（见 `go.mod` 中的版本）和 Node.js 20 以上。脚本是 bash 脚本，在 Windows 上用 Git Bash 运行。

**版本号**写在仓库根目录的 `VERSION` 文件里（三段式，如 `0.1.1`），Windows 程序、无界面服务端、Android 安装包和界面上的版本显示都从这一个文件取。**每次重新打包前先把它改大**，这样拿到包的人能分清新旧；两个构建脚本都会拒绝不是三段数字的版本号。界面左上角和“设置 → 关于”显示的是 `v0.1.1` 这样的形式，用来确认正在运行的是新包。Android 的 `versionCode` 由版本号算出来（`0.1.1` → 101），所以新包可以直接覆盖安装。

### Windows

```bash
scripts/build-windows.sh
# 输出 bin/ssh-tunnel.exe（托盘应用）和 bin/sshtunnel-headless.exe（无界面服务端）
```

脚本在 `ui/dist` 缺失时自动构建界面，并用 go-winres 给可执行文件加上图标、清单和版本信息（来自 `VERSION`）。

直接运行 `bin/ssh-tunnel.exe` 即可。配置保存在 `%APPDATA%\ssh-tunnel\config.json`（DPAPI 加密，只能由当前 Windows 用户解密）。

| 参数 | 说明 |
|---|---|
| `-data <目录>` | 改用别的数据目录 |
| `-hidden` | 启动后不显示窗口，只在托盘里（开机自启用的就是它） |

在“设置”里打开“开机自启”会写入当前用户的注册表启动项（`HKCU\Software\Microsoft\Windows\CurrentVersion\Run`，项名 `com.vj1024.sshtunnel`）；关掉开关会删除它。默认点关闭按钮是收进托盘而不是退出，隧道继续运行。

要结束或重启程序，有两个地方，效果相同：托盘图标的右键菜单（“重启”“退出”固定在最后两行，隧道再多也不会被挤出屏幕），以及“设置 → Windows”里的“重启程序”“退出程序”。“重启”会用原来的参数（包括 `-hidden`）把程序再拉起来，配置和隧道原样恢复——程序文件被新版本替换后，也是靠它切到新版。

### 无界面服务端

```bash
bin/sshtunnel-headless.exe            # 监听 http://127.0.0.1:7390
bin/sshtunnel-headless.exe -addr 127.0.0.1:7390 -data /path/to/data -open
```

浏览器打开 `http://127.0.0.1:7390` 使用。注意两点：在 Windows 上配置文件和托盘版一样用 DPAPI 加密，在其他系统上则是只允许当前用户读取的**明文 JSON**；而且应当只监听本机回环地址。服务端只接受 `Content-Type: application/json` 的请求，并校验 `Host` 和 `Origin`，用来挡住 DNS 重绑定和跨站请求。

### 构建 Android

在 Windows / Go / Node 之外还需要：

| 组件 | 用到的版本 | 用途 |
|---|---|---|
| JDK 17 以上 | Temurin 21 | 运行 Gradle |
| Android SDK 命令行工具 | `commandlinetools-win-13114758` | `sdkmanager` |
| `platform-tools`、`build-tools;37.0.0`、`platforms;android-37.0` | | 编译应用。注意这个平台的包名是 `android-37.0`，不是 `android-37` |
| NDK | `30.0.16248370` | 把 Go 引擎编成 Android 库 |
| gomobile | 见 `go.mod` 的 `tool` 指令 | 同上 |

SDK 组件用 `sdkmanager` 装（先 `sdkmanager --licenses` 接受许可）。gomobile 要求它所用的 `golang.org/x/mobile` 在本模块的依赖里，`go.mod` 已经用 `tool golang.org/x/mobile/cmd/gobind` 记下了这一点，所以只需要：

```bash
go install golang.org/x/mobile/cmd/gomobile@latest
```

构建脚本通过环境变量 `JAVA_HOME`、`ANDROID_HOME`（可选 `ANDROID_NDK_HOME`）找这些工具。没有导出它们时，会读 `android/local.properties`（不入库），里面用标准的 `sdk.dir` 写 SDK 的位置，`java.home` 写 JDK 的位置：

```properties
sdk.dir=D\:\\android-toolchain\\android-sdk
java.home=D\:\\android-toolchain\\jdk\\jdk-21.0.13.1+2
```

（`sdk.dir` 就是 Android Studio 写的那种转义过的 Windows 路径。）

然后：

```bash
scripts/build-android.sh
# 输出 bin/ssh-tunnel-<版本>.apk
```

脚本先把 Go 引擎编成 `android/app/libs/engine.aar`（arm64），把界面拷进 assets，再调用 Gradle。改了 `engine/` 下的代码要重新跑它，引擎才会更新。在 `android/keystore.properties` 里写 `storeFile`、`storePassword`、`keyAlias`、`keyPassword` 可以用自己的密钥签名；没有的话用调试密钥——自己安装可以，不要拿来发布。

最低支持 Android 8.0（API 26），包名 `com.vj1024.sshtunnel`。

## 开发

```bash
go test ./...                              # 全部测试
go test -race -count=1 ./engine/           # 引擎 + 竞态检测
go run ./cmd/testsshd                      # 测试 SSH 服务器：127.0.0.1:2222，用户 test / 密码 test
                                           # 加 -keys authorized_keys 则也接受里面的公钥
                                           # 它有一个只有自己能访问的演示页：127.0.0.1:3000
(cd ui && npm install && npm run dev)      # 界面开发服务器，/api 代理到 127.0.0.1:7390
node scripts/e2e-windows.mjs               # 驱动真实的 Windows 窗口走完整流程
node scripts/e2e-windows.mjs --autostart   # 另外开关一次开机自启（会写入再删除注册表启动项）
(cd android && ./gradlew :app:lintRelease) # Android Lint，报告在 android/app/build/reports/
```

`scripts/e2e-windows.mjs` 会自己启动测试 SSH 服务器和 `bin/ssh-tunnel.exe`（空配置、临时数据目录），通过 WebView2 的 DevTools 端口操作界面：添加服务器、确认指纹、通过隧道访问、开关隧道、输错密码再改对、从文件对话框导入私钥并用它登录（用 `ssh-keygen` 现生成一对测试密钥）、服务器换了指纹被拒绝、重启程序并确认隧道自己恢复、删除服务器、从设置里退出。文件对话框由 `scripts/e2e-dialog.ps1` 在后台操作，不需要切到前台。失败时把窗口截图存到 `bin/e2e-failed.png`，并打印窗口文字和引擎状态。

想自己看真实窗口里的情况：

```bash
SSH_TUNNEL_DEBUG_PORT=9333 bin/ssh-tunnel.exe -data /tmp/some-dir
node scripts/webview-check.mjs --eval "document.title" --screenshot shot.png
```

测试脚本启动的这个实例要和你平时开的那个并存，所以给它设了 `SSH_TUNNEL_INSTANCE_ID`：它让这一次运行有自己的单实例锁和自己的 WebView2 数据目录（`%TEMP%\ssh-tunnel-webview-<ID>`）。不设的话，第二个实例只会把已经在跑的那个窗口调到前面，然后自己退出。

### 引擎 API

界面和各平台壳都通过同一个 JSON 接口和引擎通话：`Call(method, params)` 返回 JSON，事件通过订阅推送（`state`、`log`、`config`）。

| 方法 | 参数 | 说明 |
|---|---|---|
| `config.get` | | 完整配置 |
| `server.save` | `{server}` | 新增或修改服务器（含它的隧道）；没有 ID 的是新增 |
| `server.delete` | `{id}` | 删除服务器及其隧道 |
| `server.retry` | `{id}` | 立即重试：已连接时马上探测一次（顺带刷新延迟显示），断了时跳过重连等待立即拨号 |
| `tunnel.setEnabled` | `{id, enabled}` | 开关一条隧道 |
| `hostkey.confirm` | `{serverId, fingerprint}` | 确认主机指纹；只接受服务器确实出示过的指纹 |
| `settings.save` | `{settings}` | 保存设置，各平台自己的设置放在 `settings.platform` |
| `state.get` | | 每台服务器、每条隧道的实时状态 |
| `logs.get` | `{afterSeq?, limit?}` | 读取日志 |
| `logs.clear` | | 清空日志 |
| `key.check` | `{privateKey, keyPassphrase?}` | 检查一个私钥能不能用，返回 `{type}`（如 `ssh-ed25519`）；不能用时返回 `key_needs_passphrase`（需要口令）或 `invalid_key`（原因在 `message` 里） |
| `platform.get` | | 当前平台的信息、能力和设置 |
| `platform.openUrl` | `{url}` | 用系统浏览器打开 http/https 链接 |
| `platform.batteryGuide` | | Android：引导关闭电池优化 |
| `platform.importPrivateKey` | | Windows / Android：弹出系统的文件对话框选一个私钥文件，返回 `{path, content}`，取消时返回 `null`。平台支持时 `platform.get` 的能力里有 `importKey`，没有的平台（无界面服务端）由界面自己显示文件选择框 |
| `platform.restart` | | Windows：用原参数重启程序；旧进程退出后新进程才启动，所以不会撞上单实例锁 |
| `platform.quit` | | Windows：退出程序 |

连接错误分为几类，决定了引擎怎么处理：`network`（自动重试）、`auth` / `config` / `hostkey_mismatch`（停下来等人处理）、`hostkey`（等待确认指纹）。

## 发布新版本

发布用 `scripts/release.mjs`，和构建脚本一样在 Windows 上运行（要用到 PowerShell 和 Android SDK 里的 `aapt2`）。先把两个平台都构建好，改动都提交并推送：发布的包必须和 `VERSION`、和已推送的提交对得上，脚本会先逐项检查，任何一项不满足就停下并说明原因。

- 已跟踪的文件没有未提交的改动，`HEAD` 和上游分支一致。
- `bin/ssh-tunnel.exe` 和 `bin/sshtunnel-headless.exe` 的构建信息（`go version -m`）里的提交就是 `HEAD`，构建时没有未提交的改动，文件版本等于 `VERSION`。
- `bin/ssh-tunnel-<版本>.apk` 的清单里版本等于 `VERSION`，它带的界面文件和 `ui/dist` 里的一致。
- 标签 `v<版本>` 已经存在、却指向别的提交。

```bash
node scripts/release.mjs --dry-run   # 只检查和打包，不推送、不发布
node scripts/release.mjs             # 检查、打包，然后推送标签、创建 release、上传附件
```

本地还没有 `v<版本>` 这个标签时，脚本会在 `HEAD` 上建好，`--dry-run` 也一样。之后如果又改了代码，标签就留在旧的提交上，下次运行会被最后一项拦下：用 `git tag -d v<版本>` 删掉再跑。

打包结果在 `bin/release/v<版本>/`：`ssh-tunnel-<版本>-windows-x64.zip`（两个 exe）、`ssh-tunnel-<版本>.apk` 和 `SHA256SUMS.txt`。发布说明写在 `bin/release/v<版本>.md`（不入库）；没有这个文件时，用上一个 tag 以来的提交记录代替。

正式发布需要 `GITHUB_TOKEN`，一个对本仓库有 Contents 读写权限的令牌（fine-grained 令牌选 *Contents: Read and write*）。仓库地址从 `origin` 远程识别；推送标签用的是 git 平时的凭据，和这个令牌无关。

```bash
GITHUB_TOKEN=<令牌> node scripts/release.mjs
```

release 先以草稿创建，三个附件都传完才公开发布，不会出现只有一半附件的 release。中途失败可以直接重跑：已经上传的附件不会再传，发布说明会更新。

如果是用 Git Credential Manager 登录的 GitHub（`git credential-manager github login`），可以不另外建令牌，借用它保存的凭据。令牌只出现在这一条命令的环境变量里，不会显示出来；同样不要把它写进文件或贴到别处：

```bash
GITHUB_TOKEN="$(printf 'protocol=https\nhost=github.com\n\n' | GCM_INTERACTIVE=never git credential fill | sed -n 's/^password=//p')" \
  node scripts/release.mjs
```

发布之后，不带登录把附件下载一遍，用 `sha256sum -c SHA256SUMS.txt` 核对。

## 安全说明

- 隧道只在本地监听（默认 `127.0.0.1`）。如果把监听地址改成 `0.0.0.0`，同一网络里的其他机器就能通过你的电脑访问服务器上的端口，请只在清楚后果时这么做。
- SOCKS5 没有认证，理由同上：它只应该在本机可用。
- 指纹确认是“首次信任”模式：第一次连接时请通过别的渠道（比如在服务器上运行 `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`）核对一下指纹。
- 私钥口令、密码都保存在加密的配置文件里；但它们在运行时存在于进程内存中，这是使用它们的代价。

## 后续计划

- 通过跳板机连接（`ProxyJump` 那样的多跳）。
- Android 版在真机上的验证（保活、后台限制、开机自启）。
