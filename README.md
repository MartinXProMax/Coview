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
