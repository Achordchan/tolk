; Tolk 的 Windows 安装器。AppId 沿用 2.2.2 及以前的，所以覆盖安装时系统里的
; 卸载项还是同一个。2.2.3 起主程序叫 Tolk.exe、装在 Tolk 文件夹；从旧版升级时
; 先关掉旧程序，装完删掉旧版的文件（旧版装在「大佐翻译官」文件夹，主程序同名）；
; 文件夹里别的东西不动，空了才删文件夹。
#ifndef MyAppVersion
  #error 需要 /DMyAppVersion=x.y.z
#endif
#ifndef SourceExe
  #error 需要 /DSourceExe=主程序路径
#endif
#ifndef IconFile
  #define IconFile "..\design\logo.ico"
#endif
#define MyAppName "Tolk"
#define MyAppExeName "Tolk.exe"
#define OldExeName "大佐翻译官.exe"
#define OldLnkName "大佐翻译官.lnk"
#define ApprovedKey "Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\StartupFolder"
; Tolk 的窗口靠 Microsoft Edge WebView2 运行时（#74）。这是微软给应用安装器用的
; 固定链接，下到的是两三 MB 的小安装器，它再从微软下载运行时装上。
#define WebView2Url "https://go.microsoft.com/fwlink/p/?LinkId=2124703"
#define WebView2Key "Software\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"
; 校验微软签名的 PowerShell 脚本（UTF-16LE 的 base64），和启动器的 verifyScript 一致。
#define VerifyScript "SQBtAHAAbwByAHQALQBNAG8AZAB1AGwAZQAgACgASgBvAGkAbgAtAFAAYQB0AGgAIAAkAFAAUwBIAE8ATQBFACAAJwBNAG8AZAB1AGwAZQBzAFwATQBpAGMAcgBvAHMAbwBmAHQALgBQAG8AdwBlAHIAUwBoAGUAbABsAC4AUwBlAGMAdQByAGkAdAB5AFwATQBpAGMAcgBvAHMAbwBmAHQALgBQAG8AdwBlAHIAUwBoAGUAbABsAC4AUwBlAGMAdQByAGkAdAB5AC4AcABzAGQAMQAnACkACgAkAHMAIAA9ACAARwBlAHQALQBBAHUAdABoAGUAbgB0AGkAYwBvAGQAZQBTAGkAZwBuAGEAdAB1AHIAZQAgAC0ATABpAHQAZQByAGEAbABQAGEAdABoACAAJABlAG4AdgA6AFQATwBMAEsAXwBWAEUAUgBJAEYAWQBfAEYASQBMAEUACgBpAGYAIAAoACQAcwAuAFMAdABhAHQAdQBzACAALQBlAHEAIAAnAFYAYQBsAGkAZAAnACAALQBhAG4AZAAgACQAcwAuAFMAaQBnAG4AZQByAEMAZQByAHQAaQBmAGkAYwBhAHQAZQAuAFMAdQBiAGoAZQBjAHQAIAAtAG0AYQB0AGMAaAAgACcAKABeAHwALAAgACkATwA9AE0AaQBjAHIAbwBzAG8AZgB0ACAAQwBvAHIAcABvAHIAYQB0AGkAbwBuACgALAB8ACQAKQAnACkAIAB7ACAAZQB4AGkAdAAgADAAIAB9AAoAVwByAGkAdABlAC0ATwB1AHQAcAB1AHQAIAAiACQAKAAkAHMALgBTAHQAYQB0AHUAcwApACAAJAAoACQAcwAuAFMAaQBnAG4AZQByAEMAZQByAHQAaQBmAGkAYwBhAHQAZQAuAFMAdQBiAGoAZQBjAHQAKQAiAAoAZQB4AGkAdAAgADEA"

[Setup]
AppId={{5E76B529-0B3B-4E93-AE4D-DCF0EA7174CE}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
VersionInfoVersion={#MyAppVersion}
AppPublisher=Achord
AppPublisherURL=https://github.com/Achordchan/tolk
DefaultDirName={code:InstallDir}
DefaultGroupName={#MyAppName}
PrivilegesRequired=lowest
; 上次的目录由 InstallDir 决定：旧版的「大佐翻译官」目录不沿用。
UsePreviousAppDir=no
OutputDir=..\dist
OutputBaseFilename=Tolk-setup-windows_{#MyAppVersion}
Compression=lzma
SolidCompression=yes
SetupIconFile={#IconFile}
UninstallDisplayIcon={app}\{#MyAppExeName}
CloseApplications=yes
RestartApplications=no

[Languages]
; Inno Setup 6 自带的语言里没有简体中文，用仓库里这份（取自 issrc 的 is-6_7_1 标签，
; 和 CI 上的 6.7.1 对应）。先读 Default.isl，新版加了词条而译文没跟上时也不会编译失败。
Name: "chinesesimplified"; MessagesFile: "compiler:Default.isl,ChineseSimplified.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"

[InstallDelete]
; 选了和旧版同一个目录时，旧名字的主程序。
Type: files; Name: "{app}\{#OldExeName}"
; 旧版更新包带来的图标；新包里没有，留着会让自动更新以为目录里有别人的文件。
Type: files; Name: "{app}\src\ziyuan\logo.ico"
Type: dirifempty; Name: "{app}\src\ziyuan"
Type: dirifempty; Name: "{app}\src"

[Files]
Source: "{#ExtractFilePath(SourceExe)}Tolk-core.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#SourceExe}"; DestDir: "{app}"; DestName: "{#MyAppExeName}"; Flags: ignoreversion

[Icons]
Name: "{group}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#MyAppExeName}"; Description: "{cm:LaunchProgram,{#MyAppName}}"; Flags: nowait postinstall skipifsilent

[Code]
var
  OldDir: String;
  OldUninstaller: String;
  DownloadPage: TDownloadWizardPage;

// 旧版装在哪里：同一个 AppId 的卸载项里记着。
function InitializeSetup(): Boolean;
begin
  if not RegQueryStringValue(HKCU, 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{5E76B529-0B3B-4E93-AE4D-DCF0EA7174CE}_is1', 'InstallLocation', OldDir) then
    OldDir := '';
  OldDir := RemoveBackslashUnlessRoot(OldDir);
  // 旧版自己的卸载程序（目录里可能还有别的程序的 unins000.exe）。
  if not RegQueryStringValue(HKCU, 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{5E76B529-0B3B-4E93-AE4D-DCF0EA7174CE}_is1', 'UninstallString', OldUninstaller) then
    OldUninstaller := '';
  OldUninstaller := RemoveQuotes(OldUninstaller);
  Result := True;
end;

// WebView2 装没装：微软文档给的检测办法，两处任一有版本号（不是 0.0.0.0）就算装了。
// 64 位系统上全机安装记在 32 位视图（WOW6432Node）里，所以读 HKLM32。
function HasWebView2(Root: Integer): Boolean;
var
  Version: String;
begin
  Result := RegQueryStringValue(Root, '{#WebView2Key}', 'pv', Version) and
    (Version <> '') and (Version <> '0.0.0.0');
end;

// 带 /webview2=force 时当作没装，CI 用它真的走一遍下载和安装。
function WebView2Installed(): Boolean;
begin
  if CompareText(ExpandConstant('{param:webview2|}'), 'force') = 0 then
    Result := False
  else
    Result := HasWebView2(HKLM32) or HasWebView2(HKCU);
end;

procedure InitializeWizard;
begin
  DownloadPage := CreateDownloadPage('正在安装 WebView2',
    'Tolk 的窗口要用到 Microsoft Edge WebView2 运行时，这台电脑上还没有装。', nil);
  DownloadPage.ShowBaseNameInsteadOfUrl := True;
end;

// 子进程会继承安装器的环境变量：文件路径这样传给 PowerShell，不拼进脚本。
function SetEnvironmentVariable(Name: String; Value: String): Boolean;
  external 'SetEnvironmentVariableW@kernel32.dll stdcall';

// 下载来的文件必须带有效的 Authenticode 签名，且签名者是微软，才会运行：
// HTTPS 被代理替换了内容时不能照样执行。用系统自带的 PowerShell 检查，
// 脚本和启动器的是同一份（-EncodedCommand，见 cmd/tolk-watch/webview2.go）。
function SignedByMicrosoft(Path: String): Boolean;
var
  Code: Integer;
begin
  Result := SetEnvironmentVariable('TOLK_VERIFY_FILE', Path) and
    Exec(ExpandConstant('{sys}\WindowsPowerShell\v1.0\powershell.exe'),
      '-NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand {#VerifyScript}',
      '', SW_HIDE, ewWaitUntilTerminated, Code) and (Code = 0);
  // 装完会启动 Tolk，别让它带着这个变量。
  SetEnvironmentVariable('TOLK_VERIFY_FILE', '');
end;

// 下载微软的小安装器并静默运行；安装器不是用管理员身份运行的，WebView2 装给当前用户。
// 装好返回空串，否则返回原因。
function InstallWebView2(): String;
var
  Setup: String;
  Code: Integer;
begin
  Result := '';
  Setup := ExpandConstant('{tmp}\MicrosoftEdgeWebview2Setup.exe');
  if not WizardSilent then
    DownloadPage.Show;
  try
    try
      if WizardSilent then
        DownloadTemporaryFile('{#WebView2Url}', 'MicrosoftEdgeWebview2Setup.exe', '', nil)
      else begin
        DownloadPage.Clear;
        DownloadPage.Add('{#WebView2Url}', 'MicrosoftEdgeWebview2Setup.exe', '');
        DownloadPage.Download;
      end;
      Log('WebView2: downloaded');
    except
      Result := '下载失败：' + GetExceptionMessage;
      Exit;
    end;
    if not SignedByMicrosoft(Setup) then
    begin
      Result := '下载的安装程序没有通过微软签名校验，没有运行它';
      Exit;
    end;
    Log('WebView2: signature verified');
    if not WizardSilent then
    begin
      DownloadPage.SetText('正在安装 WebView2', '要联网从微软下载，可能要几分钟，请稍候……');
      DownloadPage.ProgressBar.Style := npbstMarquee;
    end;
    if not Exec(Setup, '/silent /install', '', SW_HIDE, ewWaitUntilTerminated, Code) then
    begin
      Result := '安装程序没能运行：' + SysErrorMessage(Code);
      Exit;
    end;
    Log('WebView2: setup exit code ' + IntToStr(Code));
    if not (HasWebView2(HKLM32) or HasWebView2(HKCU)) then
      Result := Format('安装程序结束了（退出码 %d），但系统里还是没有 WebView2', [Code]);
  finally
    if not WizardSilent then
    begin
      DownloadPage.ProgressBar.Style := npbstNormal;
      DownloadPage.Hide;
    end;
  end;
end;

// 开始安装前先补上 WebView2；没装成也照常装 Tolk，只是告诉用户还得手动装。
function NextButtonClick(CurPageID: Integer): Boolean;
var
  Error: String;
begin
  Result := True;
  if (CurPageID <> wpReady) or WebView2Installed() then
    Exit;
  Error := InstallWebView2();
  if Error <> '' then
  begin
    Log('WebView2: ' + Error);
    // 静默安装没人点「确定」：只记日志，照常装完。
    if not WizardSilent then
      MsgBox('WebView2 没有装成：' + Error + '。' + #13#10#13#10 +
      'Tolk 会照常装好，但要先装上 WebView2 才能打开。请打开下面的地址手动下载安装：' + #13#10 +
      '{#WebView2Url}', mbError, MB_OK);
  end;
end;

// 2.2.3 及以后装过的就装回原处；2.2.2 及以前的「大佐翻译官」目录换成 Tolk 目录。
function InstallDir(Param: String): String;
begin
  if (OldDir <> '') and not FileExists(AddBackslash(OldDir) + '{#OldExeName}') then
    Result := OldDir
  else
    Result := ExpandConstant('{localappdata}\Programs\Tolk');
end;

// 旧版主程序换了名字，安装器的“关闭正在运行的程序”认不出它，所以直接结束它。
function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Code: Integer;
begin
  Exec(ExpandConstant('{sys}\taskkill.exe'), '/F /IM "{#OldExeName}"', '', SW_HIDE, ewWaitUntilTerminated, Code);
  Result := '';
end;

// 旧版目录里属于旧版的文件：主程序、更新包带来的文件、旧的卸载程序。
procedure DeleteOldFiles(Dir: String);
begin
  Dir := AddBackslash(Dir);
  DeleteFile(Dir + '{#OldExeName}');
  DeleteFile(Dir + 'update_manifest.json');
  DeleteFile(Dir + 'LICENSE');
  DeleteFile(Dir + 'DeepLX-LICENSE');
  DeleteFile(Dir + 'src\ziyuan\logo.ico');
  // 只删旧版自己的卸载程序：卸载项里记着的那个，且就在这个目录里。
  if (OldUninstaller <> '') and
     (CompareText(AddBackslash(ExtractFileDir(OldUninstaller)), Dir) = 0) then
  begin
    DeleteFile(OldUninstaller);
    DeleteFile(ChangeFileExt(OldUninstaller, '.dat'));
    DeleteFile(ChangeFileExt(OldUninstaller, '.msg'));
  end;
  // 只删空了的文件夹：用户放进去的别的东西都留着。
  RemoveDir(Dir + 'src\ziyuan');
  RemoveDir(Dir + 'src');
  RemoveDir(RemoveBackslashUnlessRoot(Dir));
end;

// 开机自启：2.2.2 及以前的快捷方式叫「大佐翻译官」、指向旧主程序，旧主程序一删
// 它就失效了。不等新版打开再修（静默安装、没勾“运行”时不会打开），装的时候就
// 换成指向新主程序的 Tolk 快捷方式，「启动应用」里的开关状态一起带过去。
// Tolk 快捷方式本来就在的，也指到这次装的位置。
procedure MoveStartupShortcut;
var
  OldLnk, NewLnk: String;
  Approved: AnsiString;
begin
  OldLnk := ExpandConstant('{userstartup}\{#OldLnkName}');
  NewLnk := ExpandConstant('{userstartup}\Tolk.lnk');
  if not FileExists(OldLnk) and not FileExists(NewLnk) then
    Exit;
  if FileExists(OldLnk) and not FileExists(NewLnk) and
     RegQueryBinaryValue(HKCU, '{#ApprovedKey}', '{#OldLnkName}', Approved) then
    RegWriteBinaryValue(HKCU, '{#ApprovedKey}', 'Tolk.lnk', Approved);
  try
    CreateShellLink(NewLnk, 'Tolk', ExpandConstant('{app}\{#MyAppExeName}'), '',
      ExpandConstant('{app}'), ExpandConstant('{app}\{#MyAppExeName}'), 0, SW_SHOWNORMAL);
  except
    Log('开机自启快捷方式没建成：' + GetExceptionMessage);
    Exit;
  end;
  if FileExists(OldLnk) then
  begin
    DeleteFile(OldLnk);
    RegDeleteValue(HKCU, '{#ApprovedKey}', '{#OldLnkName}');
  end;
end;

// 桌面快捷方式：旧版装的 Tolk 快捷方式指向旧主程序。这次没勾“创建桌面快捷方式”
// 时安装器不会碰它，旧主程序一删它就打不开了，所以只要它在就指到新主程序。
procedure RetargetDesktopShortcut;
var
  Lnk: String;
begin
  Lnk := ExpandConstant('{autodesktop}\{#MyAppName}.lnk');
  if not FileExists(Lnk) then
    Exit;
  try
    CreateShellLink(Lnk, '{#MyAppName}', ExpandConstant('{app}\{#MyAppExeName}'), '',
      ExpandConstant('{app}'), ExpandConstant('{app}\{#MyAppExeName}'), 0, SW_SHOWNORMAL);
  except
    Log('桌面快捷方式没改成：' + GetExceptionMessage);
  end;
end;

// 装好后先修开机自启，再清掉旧版：只在旧目录确实是旧版的（里面有旧主程序）且不是这次的目录时。
procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssPostInstall then
  begin
    MoveStartupShortcut;
    RetargetDesktopShortcut;
  end;
  if (CurStep = ssPostInstall) and (OldDir <> '') and
     (CompareText(OldDir, RemoveBackslashUnlessRoot(ExpandConstant('{app}'))) <> 0) and
     FileExists(AddBackslash(OldDir) + '{#OldExeName}') then
    DeleteOldFiles(OldDir);
end;
