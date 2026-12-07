; CoView's own steps in the installer MyGo makes (mygo.json windows.installerInclude).
; The installer runs without admin rights, so CoView itself adds its firewall rules,
; with one UAC prompt, the first time it opens a room or shares.
!include "LogicLib.nsh"
!include "nsDialogs.nsh"
!include "WinMessages.nsh"
Var RemoveData
Var FolderOK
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

; CoView updates itself as this user: it renames files in its folder and makes a work folder next to
; it. So it goes in a folder this user can write to, whose parent they can write to as well, never
; one an administrator made (as C:\Software can be), where every file would fail to install.

; Whether this user can make a folder, and a file in it, in the folder on the stack, or in the
; nearest folder above it that exists: "1" or "0" on the stack.
Function CanWrite
  Exch $0
  Push $1
  ${DoUntil} ${FileExists} "$0\*.*"
    ${GetParent} $0 $0
    ${If} $0 == ""
      ${Break}
    ${EndIf}
  ${Loop}
  StrCpy $1 1
  ${If} $0 != ""
    ; A folder, not a file: users may make folders but not files in C:\ itself, and own what they make
    ClearErrors
    CreateDirectory "$0\.coview-write-test"
    FileOpen $1 "$0\.coview-write-test\test" w
    ${If} ${Errors}
      StrCpy $1 0
    ${Else}
      FileClose $1
      StrCpy $1 1
    ${EndIf}
    Delete "$0\.coview-write-test\test"
    RMDir "$0\.coview-write-test"
  ${EndIf}
  StrCpy $0 $1
  Pop $1
  Exch $0
FunctionEnd

; "1" on the stack when CoView can be installed in $INSTDIR and update itself there.
Function InstallFolderOK
  Push $0
  Push $INSTDIR
  Call CanWrite
  Pop $0
  ${If} $0 == 1
    ${GetParent} $INSTDIR $0
    Push $0
    Call CanWrite
    Pop $0
  ${EndIf}
  Exch $0
FunctionEnd

; An earlier install in such a folder (installed as administrator) is not offered again.
!macro customInit
  Call InstallFolderOK
  Pop $FolderOK
  ${If} $FolderOK == 0
    StrCpy $INSTDIR "$LOCALAPPDATA\Programs\CoView"
  ${EndIf}
!macroend

; The folder page keeps Next off for such a folder, and says why.
Function .onVerifyInstDir
  Call InstallFolderOK
  Pop $FolderOK
  Push $0
  FindWindow $0 "#32770" "" $HWNDPARENT
  GetDlgItem $0 $0 1006 ; the folder page's text above the folder
  ${If} $FolderOK == 1
    SendMessage $0 ${WM_SETTEXT} 0 "STR:CoView 会装在下面的文件夹里，以后也在这里自动更新。不要用管理员身份运行安装程序。"
  ${Else}
    SendMessage $0 ${WM_SETTEXT} 0 "STR:这个文件夹需要管理员权限才能写入，CoView 装在这里就没法自动更新。请换一个文件夹，比如默认的 $LOCALAPPDATA\Programs\CoView。"
  ${EndIf}
  Pop $0
  StrCmp $FolderOK 1 +2
  Abort
FunctionEnd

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
