# CoView

和朋友一起看游戏或视频画面的 Windows 工具：房间里一个人共享一个窗口（画面和这个程序的声音），其他人只看、不能操作。只走局域网或 Tailscale，没有中心服务器。

- 共享端改自 [Sunshine](https://github.com/LizardByte/Sunshine)：只捕获选中的窗口、只录它的声音、丢弃所有输入。
- 观看端改自 [Moonlight](https://github.com/moonlight-stream/moonlight-qt)：只看不操作，用证书互认，不用输 PIN。
- 外壳 CoView.exe 用 Go 和 [MyGo](https://github.com/egoist/mygo)写成，界面用 MyGo 的原生 UI（Go 写、GPU 绘制，不用网页和 WebView2），负责房间、界面和启停上面两个程序。

## 目录

| 目录 | 内容 |
|---|---|
| `coview/` | CoView.exe：房间服务、界面（`ui*.go`）、子进程管理；`mygo.json` 和 `installer.nsh` 是安装包配置 |
| `scripts/windows/` | Windows 上的脚本：装工具链、编译共享端和观看端、打绿色版、打安装包、单机压测 |
| `Sunshine/` | 共享端，[MartinXProMax/Sunshine](https://github.com/MartinXProMax/Sunshine) 的 `coview-m1` 分支 |
| `moonlight-qt/` | 观看端，[MartinXProMax/moonlight-qt](https://github.com/MartinXProMax/moonlight-qt) 的 `coview-m1` 分支 |
| `design/` | 界面草稿 |

## 在 Windows 上编译

```powershell
git clone --recursive https://github.com/MartinXProMax/Coview.git
cd Coview
powershell -ExecutionPolicy Bypass -File scripts\windows\setup-toolchain.ps1   # 只需一次
powershell -ExecutionPolicy Bypass -File scripts\windows\build-sunshine.ps1
powershell -ExecutionPolicy Bypass -File scripts\windows\build-moonlight.ps1
cd coview; go build -ldflags=-H=windowsgui -o CoView.exe .; cd ..
```

之后：

- 绿色版（文件夹和 zip）：`scripts\windows\package.ps1`，输出在 `dist\`。
- 安装包：`scripts\windows\build-installer.ps1`，输出 `dist\installer\windows-amd64\coview-setup-<版本>-amd64.exe`。
- 一台电脑上开两个实例测试：`CoView.exe --data %APPDATA%\CoView-B`，或者用 `scripts\windows\test-two-instances.ps1`。

## 发布新版本（自动更新）

装好的 CoView 每天检查一次 [GitHub Releases](https://github.com/MartinXProMax/Coview/releases) 里最新的版本，有新版本就在顶栏提示，点一下离开房间、下载、重启。更新包用 `.update-keys\mygo-update.key` 签名，CoView 只认这把钥匙签过的更新。这个文件夹不进 git，请另外备份（比如密码管理器）：丢了它，已经装好的 CoView 就再也收不到更新。

1. 把 `coview\mygo.json` 的 `version` 改成新版本号，在 `CHANGELOG.md` 加上同名的 `## x.y.z` 一节，写给用户看的更新说明。
2. 运行 `scripts\windows\build-installer.ps1`。`dist\installer\windows-amd64\` 里会多出 `coview-x.y.z-windows-amd64.tar.gz`、可能有的 `*.delta`（从旧版本的增量包）和 `update-windows-amd64.json`。
3. 在 GitHub 上建 `vx.y.z` 的 Release，先传安装包、`.tar.gz` 和 `.delta`，最后传 `update-windows-amd64.json`，然后发布（不要勾预发布）。用 gh 的话（第一次发布没有 `.delta`，把 `*.delta` 去掉）：

```bash
cd dist/installer/windows-amd64
gh release create vx.y.z --repo MartinXProMax/Coview --title vx.y.z --notes-file <更新说明> coview-setup-x.y.z-amd64.exe coview-x.y.z-windows-amd64.tar.gz *.delta
gh release upload vx.y.z --repo MartinXProMax/Coview update-windows-amd64.json
```

只有用安装包装的 CoView 会自动更新；绿色版和 `go build` 出来的不会。

## 许可证

CoView 以 [GNU 通用公共许可证第 3 版（GPL-3.0）](LICENSE) 发布。

共享端改自 [Sunshine](https://github.com/LizardByte/Sunshine)，观看端改自 [Moonlight](https://github.com/moonlight-stream/moonlight-qt)。这两个项目也都是 GPL-3.0，修改版放在 [MartinXProMax/Sunshine](https://github.com/MartinXProMax/Sunshine) 和 [MartinXProMax/moonlight-qt](https://github.com/MartinXProMax/moonlight-qt) 的 `coview-m1` 分支上，本仓库通过子模块引用它们。每个版本都有同名标签，用 `git clone --recursive --branch vX.Y.Z` 就能拿到这个版本的全部源码。安装包里的 `licenses` 文件夹附有第三方库的许可说明。
