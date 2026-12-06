CoView 测试版（绿色版，不用安装）

解压后双击 CoView.exe。设置和日志在 %APPDATA%\CoView，删掉文件夹即卸载干净。

【电脑要求】
- Windows 11，或 Windows 10 2004 及以上，64 位。
- 要共享画面的一方需要能硬件编码的显卡（NVIDIA、AMD 或 Intel 核显）。
- 只单独录被共享程序的声音需要 Windows 11；更早的系统会录整台电脑的声音。
- 界面要用 Microsoft Edge WebView2 运行库（Windows 11 自带）。缺的话 CoView 会弹窗给出下载页面。

【两台电脑怎么连上】
- 在同一个路由器/WiFi 下：直接用。
- 不在同一个网络：两人都装 Tailscale（https://tailscale.com/download）并加入同一个 tailnet
  （房主在 Tailscale 网页后台邀请对方，或者对方登录房主邀请的账号）。

【第一次运行】
Windows 会弹出“Windows 安全中心警报”，对 CoView 和 sunshine 都点“允许访问”，
“专用网络”和“公用网络”最好都勾上。
如果不小心点了取消：控制面板 > Windows Defender 防火墙 > 允许应用通过防火墙，
把 CoView 和 sunshine 都勾上（专用、公用）。

【怎么用】
1. 房主：填昵称，点“创建房间”，把页面上显示的地址和 6 位口令发给朋友。
2. 朋友：填昵称，在“附近的房间”里点房主的房间（找不到就手动填地址），填口令，点“加入”。
3. 想共享的人点“开始共享”，选游戏或播放器窗口；其他人会自动弹出观看窗口。
   观看窗口只能看，不能操作对方电脑。

【出问题时】
把 %APPDATA%\CoView 整个文件夹压缩发回来（里面没有密码，只有日志和这台电脑的 CoView 身份证书）。
