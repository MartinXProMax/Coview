# CoView

和朋友一起看游戏或视频画面的 Windows 工具：房间里一个人共享一个窗口（画面和这个程序的声音），其他人只看、不能操作。只走局域网或 Tailscale，没有中心服务器。

- 共享端改自 [Sunshine](https://github.com/LizardByte/Sunshine)：只捕获选中的窗口，只录所属程序及其子进程的声音，丢弃所有输入。不支持进程音频采集或采集失败时只共享画面，不会改录整个设备。
- 观看端改自 [Moonlight](https://github.com/moonlight-stream/moonlight-qt)：只看不操作，用证书互认，不用输 PIN。
- 外壳 CoView.exe 用 Go 和 [MyGo](https://github.com/egoist/mygo)写成，界面用 MyGo 的原生 UI（Go 写、GPU 绘制，不用网页和 WebView2），负责房间、聊天、界面和启停上面两个程序。
- 语音聊天在 CoView.exe 里（`coview/voice`）：[Pion WebRTC](https://github.com/pion/webrtc) 传输，房主的 CoView 把每个人的语音原样转给其他人；[Opus](https://opus-codec.org/) 编码；[WebRTC 音频处理模块](https://gitlab.freedesktop.org/pulseaudio/webrtc-audio-processing)做回声消除、降噪和自动音量，回声参考取扬声器回放，所以外放的画面声音也会被消掉；[miniaudio](https://miniaud.io/)（[malgo](https://github.com/gen2brain/malgo)）管麦克风和扬声器。
- 背景音乐走同一条连接上的另一路立体声 Opus（128 kbps），同一时间由一个人（DJ）放，房主的 CoView 转给其他人；没加入语音的人也只听不说地连着。歌曲用 MyGo 的解码器（mp3、flac、ogg、m4a、wav）在本机解码；也可以放一个音乐软件的声音，用 Windows 的进程环回只录那一个程序（和共享端的 Sunshine 一样，需要 Windows build 20348 起，即 Windows 11 或 Windows Server 2022 及更新版本）。

## 目录

| 目录 | 内容 |
|---|---|
| `coview/` | CoView.exe：房间服务、界面（`ui*.go`）、子进程管理；`mygo.json` 和 `installer.nsh` 是安装包配置 |
| `coview/voice/` | 语音：房主的转发（`sfu.go`）、成员的连接（`conn.go`）、声卡、混音和处理（`engine.go`，要 cgo；各路音量和压低在 `levels.go`）；`cmd/voicetest` 是在真机上检查这条链路的小工具 |
| `coview/sound.go`、`music.go`、`ui_sound.go` | 声音控制台：引擎的启停（只听、说话）、背景音乐的播放器和曲库、推子和音乐卡片；`audiosession_windows.go` 在有人说话时压低观看端的音量 |
| `coview/appaudio.go`、`appaudio_windows.go` | 放音乐软件的声音：列出正在出声的程序（Windows 音频会话）、按进程录音（进程环回）、跟着窗口标题更新歌名 |
| `coview/sfx.go`、`sfx_builtin.go` | 音效板：房间里的音效接口（按内容哈希上传一次、播放、长轮询）、控制器里的音效板和快捷键；`sfx_builtin.go` 读入自带的 9 个音效（`coview/sfx` 里的录音），并留着 0.4.0 合成的旧音效，旧的音效板还能放 |
| `build.cmd`、`scripts/windows/` | 编译入口和它调用的脚本：装工具链、编译共享端、观看端和语音库、打绿色版和安装包；还有单机多开和压测脚本 |
| `Sunshine/` | 共享端，[MartinXProMax/Sunshine](https://github.com/MartinXProMax/Sunshine) 的 `coview-m1` 分支 |
| `moonlight-qt/` | 观看端，[MartinXProMax/moonlight-qt](https://github.com/MartinXProMax/moonlight-qt) 的 `coview-m1` 分支 |
| `design/` | 界面草稿 |

## 在 Windows 上编译

所有编译都从仓库根目录的 `build` 开始（PowerShell 或 cmd 都行）：

```powershell
git clone --recursive https://github.com/MartinXProMax/Coview.git
cd Coview
.\build setup        # 装工具链（Git、MSYS2、Go、Node、7-Zip、VS C++、Qt），每台电脑一次，装完开一个新窗口
.\build installer    # 打安装包：缺的部分（共享端、观看端、语音库）先编好，跑测试，再打包
```

| 命令 | 做什么 | 输出 | 日志 |
|---|---|---|---|
| `.\build` | 编译 CoView.exe，日常改代码用；编过语音库就带语音 | `coview\CoView.exe` | `logs\build-app.log` |
| `.\build test` | `go vet` 和 `go test` | | `logs\test.log` |
| `.\build installer` | 发布用的安装包，缺什么先编什么，先跑测试（`-SkipTests` 跳过） | `dist\installer\windows-amd64\` | `logs\build-installer.log` |
| `.\build zip` | 绿色版（文件夹和 zip） | `dist\CoView\`、`dist\CoView-<时间>.zip` | `logs\package.log` |
| `.\build setup` | 装工具链，每台电脑一次 | | `logs\setup-toolchain.log` |
| `.\build sunshine` | 重新编译共享端 | `Sunshine\build\sunshine.exe` | `logs\build-sunshine.log` |
| `.\build moonlight` | 重新编译观看端 | `moonlight-qt\build\deploy-x64-release\` | `logs\build-moonlight.log` |
| `.\build voice-libs` | 编译语音用的 C 库（回声消除、降噪），每台电脑一次，约 20–30 分钟 | `dist\voice-libs\` | `logs\build-voice-libs.log` |

下载慢或者连不上（GitHub、Go 模块）时，任何一步都可以加 `-Proxy http://127.0.0.1:7890`，所有下载都会走这个代理。没有自己设过 `GOPROXY` 的话，Go 模块默认先从 goproxy.cn 下载，再试 proxy.golang.org；`go.sum` 固定了每个模块的哈希，镜像换不了代码。

可以一次写几个，比如 `.\build test zip`。不管写的顺序，都按依赖顺序跑：工具链、共享端、观看端、语音库、CoView.exe、测试、绿色版、安装包。哪一步失败就停下，最后列出每步的结果、用时和日志。

没编过语音库时，`.\build` 和 `.\build test` 照样能用，只是编出来的 CoView 没有语音（加入语音的按钮不出现）；安装包一定带语音。想手动跑 go 命令又要语音时，先在 PowerShell 里运行 `. .\scripts\windows\voice-env.ps1`。

`scripts\windows\` 里的其他脚本由 `build` 调用，一般不用直接运行。测试用的两个：

- 一台电脑上开两个实例：`scripts\windows\test-two-instances.ps1`，或者 `CoView.exe --data %APPDATA%\CoView-B`。
- 一个人共享、多个人看的压测：`scripts\windows\test-load.ps1`。

## 发布新版本（自动更新）

装好的 CoView 每天检查一次 [GitHub Releases](https://github.com/MartinXProMax/Coview/releases) 里最新的版本，有新版本就在顶栏提示，点一下离开房间、下载、重启。更新包用 `.update-keys\mygo-update.key` 签名，CoView 只认这把钥匙签过的更新。这个文件夹不进 git，请另外备份（比如密码管理器）：丢了它，已经装好的 CoView 就再也收不到更新。

1. 把 `coview\mygo.json` 的 `version` 改成新版本号，在 `CHANGELOG.md` 加上同名的 `## x.y.z` 一节，写给用户看的更新说明。
2. 运行 `.\build installer`。`dist\installer\windows-amd64\` 里会多出 `coview-x.y.z-windows-amd64.tar.gz`、可能有的 `*.delta`（从旧版本的增量包）和 `update-windows-amd64.json`。
3. 在 GitHub 上建 `vx.y.z` 的 Release，先传安装包、`.tar.gz` 和 `.delta`，最后传 `update-windows-amd64.json`，然后发布（不要勾预发布）。用 gh 的话（第一次发布没有 `.delta`，把 `*.delta` 去掉）：

```bash
cd dist/installer/windows-amd64
gh release create vx.y.z --repo MartinXProMax/Coview --title vx.y.z --notes-file <更新说明> coview-setup-x.y.z-amd64.exe coview-x.y.z-windows-amd64.tar.gz *.delta
gh release upload vx.y.z --repo MartinXProMax/Coview update-windows-amd64.json
```

只有用安装包装的 CoView 会自动更新；绿色版和 `go build` 出来的不会。

## 许可证

CoView 以 [GNU 通用公共许可证第 3 版（GPL-3.0）](LICENSE) 发布。

共享端改自 [Sunshine](https://github.com/LizardByte/Sunshine)，观看端改自 [Moonlight](https://github.com/moonlight-stream/moonlight-qt)。这两个项目也都是 GPL-3.0，修改版放在 [MartinXProMax/Sunshine](https://github.com/MartinXProMax/Sunshine) 和 [MartinXProMax/moonlight-qt](https://github.com/MartinXProMax/moonlight-qt) 的 `coview-m1` 分支上，本仓库通过子模块引用它们。每个版本都有同名标签，用 `git clone --recursive --branch vX.Y.Z` 就能拿到这个版本的全部源码。语音用到的 Pion（MIT）、Opus（BSD-3）、webrtc-audio-processing（BSD-3）、abseil-cpp（Apache-2.0）和 miniaudio（公有领域或 MIT-0）都可以和 GPL-3.0 一起发布。安装包里的 `licenses` 文件夹附有第三方库的许可说明。音效板自带的音效是 [Freesound](https://freesound.org) 上以 CC0 或 CC BY 4.0 分享的录音，每个音效的作者、出处和许可见 [Sound-Effects-CREDITS.txt](scripts/windows/licenses/Sound-Effects-CREDITS.txt)，安装包的 `licenses` 文件夹里也有一份。
