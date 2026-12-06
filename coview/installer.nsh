; CoView's own steps in the installer MyGo makes (mygo.json windows.installerInclude).
; The installer runs without admin rights, so CoView itself adds its firewall rules,
; with one UAC prompt, the first time it opens a room or shares.
!include "LogicLib.nsh"
!include "nsDialogs.nsh"
Var RemoveData
Var RemoveDataBox

; An uninstaller page: keep the settings and this PC's CoView identity (the default), or remove them.
!macro customUnPage
  !insertmacro MUI_HEADER_TEXT "卸载 CoView" "选择是否保留设置。"
  nsDialogs::Create 1018
  Pop $0
  ${NSD_CreateLabel} 0 0 100% 24u "默认保留设置，重新安装后昵称、播放设置和这台电脑的身份都还在。"
  Pop $0
  ${NSD_CreateCheckbox} 0 30u 100% 12u "同时删除设置、日志和身份（%APPDATA%\CoView）"
  Pop $RemoveDataBox
  nsDialogs::Show
!macroend

!macro customUnPageLeave
  ${NSD_GetState} $RemoveDataBox $RemoveData
!macroend

!macro customUnInstall
  ; Rules CoView added name its programs. Deleting them needs admin rights, so ask (one UAC prompt)
  ; only when there are any. Reading the rules needs none; netsh cannot list them by program.
  ${IfNot} ${Silent}
    nsExec::Exec `powershell -NoProfile -NonInteractive -Command "if (Get-NetFirewallApplicationFilter -Program '$INSTDIR\CoView.exe','$INSTDIR\host\sunshine.exe' -ErrorAction SilentlyContinue) { exit 0 }; exit 1"`
    Pop $0
    ${If} $0 == 0
      ExecShellWait "runas" "cmd.exe" '/c netsh advfirewall firewall delete rule name=all program="$INSTDIR\CoView.exe" & netsh advfirewall firewall delete rule name=all program="$INSTDIR\host\sunshine.exe"' SW_HIDE
    ${EndIf}
  ${EndIf}
  ${If} $RemoveData == ${BST_CHECKED}
    RMDir /r "$APPDATA\CoView"
    RMDir /r "$LOCALAPPDATA\CoView" ; WebView2's cache of the page
  ${EndIf}
!macroend
