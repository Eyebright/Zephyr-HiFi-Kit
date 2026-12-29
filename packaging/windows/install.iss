; Zephyr HiFi Kit — Windows server installer (Inno Setup 6).
;
; Compiled by scripts/build-windows-installer.sh, which CI runs on a Windows runner:
;   iscc /DVersion=1.21.22 /DSourceDir="..\release\Zephyr-HiFi-Kit-server-1.21.22-windows-amd64" install.iss
; Both /D values have defaults below, so a plain  iscc install.iss  works from a checkout whose
; release/ directory was filled by scripts/build-release.sh.
;
; Why this exists: the ZIP and start.ps1 route stays supported and documented, but a machine that is
; meant to play music after a reboot needs something that puts the files in one stable place, gives the
; user a start-at-sign-in entry, and — the part nobody does by hand — takes all of it back out again.
;
; Deliberate limits, each of them a decision rather than an omission:
;   * No Windows Service. The server is a foreground process by design; running it as a service puts it
;     outside the user's audio session, and a WinMM output opened from Session 0 plays to no device at
;     all. Start-at-sign-in is the honest approximation of "always on" for this build.
;   * Per-user install under %LOCALAPPDATA%\Zephyr-HiFi-Kit\server with no administrator token. That is
;     the tree start.ps1 already uses for data, so the ZIP route and the installer route agree on where
;     the library index, covers and credentials live, and an operator never has to explain two layouts.
;   * No firewall rule and no machine-wide setting. A per-user installer cannot make that change, and a
;     silent inbound rule for TCP 8080/7800 is not this product's decision to make; INSTALL.md §2 keeps
;     the firewall steps with the operator.
;   * Uninstall never touches the data directory. Deleting an index the operator built over weeks in
;     order to remove 20 MB of program files would be the wrong default.

#define MyAppName "Zephyr HiFi Kit Server"
#ifndef Version
  #define Version "1.21.22"
#endif
; The staged Windows bundle from scripts/build-release.sh. It is the contract: the same directory the CI
; job verifies file by file, including the assertion that it carries no cliairplay directory.
#ifndef SourceDir
  #define SourceDir "..\..\release\Zephyr-HiFi-Kit-server-" + Version + "-windows-amd64"
#endif
; Where the compiled setup.exe lands. build-windows-installer.sh passes /DOutDir so a CI workspace can
; collect the artifact next to the other release files; the default is the repository's release/ tree.
#ifndef OutDir
  #define OutDir "..\..\release"
#endif

[Setup]
; An identity, not a name: Setup finds the previous installation through this value, so changing it
; turns every upgrade into a second installation sitting beside the first.
AppId={{8A6C3F4E-1B7D-4E2A-9C5B-6D0F2A4E8B17}
AppName={#MyAppName}
AppVersion={#Version}
AppVerName={#MyAppName} {#Version}
AppPublisher=Zephyr HiFi Kit
AppPublisherURL=https://zephyr.hk
AppSupportURL=https://github.com/Eyebright/Zephyr-HiFi-Kit/issues
AppUpdatesURL=https://github.com/Eyebright/Zephyr-HiFi-Kit/releases
DefaultDirName={localappdata}\Zephyr-HiFi-Kit\server
DefaultGroupName=Zephyr HiFi Kit
; The server binds 127.0.0.1:8080 by default and needs no elevation; asking for an admin token would
; imply it can register a service or open a port in the firewall, which it does not do.
PrivilegesRequired=lowest
; amd64 binaries only: the release has no windows/arm64 server executable. x64compatible keeps 32-bit x86
; Windows out (the EXE cannot run there) while allowing Arm64 Windows 11, where the OS emulates x64 and both
; the Go binary and WinMM work; nothing here pretends an arm64 build exists. The value needs Inno Setup
; 6.3+, which scripts/build-windows-installer.sh checks before compiling.
ArchitecturesAllowed=x64compatible
DisableProgramGroupPage=yes
DisableWelcomePage=no
LicenseFile={#SourceDir}\LICENSE
OutputDir={#OutDir}
OutputBaseFilename=Zephyr-HiFi-Kit-server-{#Version}-windows-amd64-setup
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
UninstallDisplayName={#MyAppName} {#Version}
UninstallDisplayIcon={app}\Zephyr-HiFi-Kit-server.exe
; The executable is stopped in PrepareToInstall below, in the operator's own words, rather than through
; Inno's generic "these applications are using files" dialog with an executable name in it.
CloseApplications=no

[Files]
; One line, because the bundle directory is the thing build-release.sh assembles and CI checks: server
; executable, start.ps1, the terminal dist/ set, remote/ (the zephyr-remote client pair plus its
; WebView2Loader.dll), the three READMEs, INSTALL.md, LICENSE, NOTICE, THIRD_PARTY_NOTICES.md and
; SHA256SUMS. Copying the curated directory instead of a hand-written file list is what keeps the
; installer and the ZIP from drifting apart; recursesubdirs carries remote/ in as a unit, loader next
; to the exe exactly where WebView2 resolves it.
Source: "{#SourceDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[Icons]
Name: "{userprograms}\{#MyAppName}"; Filename: "powershell.exe"; Parameters: "-NoProfile -ExecutionPolicy Bypass -File ""{app}\start.ps1"""; WorkingDir: "{app}"; IconFilename: "{app}\Zephyr-HiFi-Kit-server.exe"; Comment: "Start Zephyr HiFi Kit Server"
Name: "{userprograms}\Open the console"; Filename: "http://localhost:8080/"
; The remote is the point-and-click surface most installs actually want, so it gets its own entry
; without a task gate; its icon comes from the exe's embedded version resource. The desktop
; shortcut stays opt-in — a desktop icon is personal taste, not a decision to make for people.
Name: "{userprograms}\Zephyr HiFi Kit Remote"; Filename: "{app}\remote\zephyr-remote.exe"; Comment: "Control Zephyr HiFi Kit playback"
Name: "{userdesktop}\Zephyr HiFi Kit Remote"; Filename: "{app}\remote\zephyr-remote.exe"; Tasks: desktopicon; Comment: "Control Zephyr HiFi Kit playback"
; {autostart} is the current user's Startup folder: visible in Explorer and in Task Manager's Startup
; tab, removable by the user without a registry editor, and deleted again by the uninstaller.
Name: "{userstartup}\{#MyAppName}"; Filename: "powershell.exe"; Parameters: "-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File ""{app}\start.ps1"""; WorkingDir: "{app}"; IconFilename: "{app}\Zephyr-HiFi-Kit-server.exe"; Tasks: autostart

[Tasks]
Name: "autostart"; Description: "Start the server when this user signs in"; GroupDescription: "Startup: server-local audio needs a signed-in session. If the machine is left at the lock screen, WinMM output may be unavailable."
Name: "desktopicon"; Description: "Create a desktop shortcut for the remote"; GroupDescription: "Additional shortcuts:"; Flags: unchecked

[Run]
; Hidden window so the first run is the console page rather than a black box; skipifsilent keeps an
; unattended install from starting a player nobody asked to hear.
Filename: "powershell.exe"; Parameters: "-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File ""{app}\start.ps1"""; WorkingDir: "{app}"; Description: "Start the server now (console: http://localhost:8080/)"; Flags: postinstall nowait skipifsilent
; Opt-in as well: the server start above is the expected post-install step, and opening the remote
; before a source is configured shows it with nothing to point at. The GUI discovers servers on the
; LAN by itself, so the box is there for the "installed on the hi-fi PC, sitting on the sofa" case.
Filename: "{app}\remote\zephyr-remote.exe"; Description: "Open the remote now"; Flags: postinstall nowait skipifsilent unchecked

[Code]
const
  ServerExecutable = 'Zephyr-HiFi-Kit-server.exe';

procedure StopServer;
var
  ResultCode: Integer;
begin
  // Best effort: taskkill exits non-zero when nothing is running, which is the normal case. The
  // executable cannot be replaced while it is loaded, so an upgrade has to close it first.
  Exec('taskkill.exe', '/f /im ' + ServerExecutable, '', SW_HIDE, ewWaitUntilTerminated, ResultCode);
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  Result := '';
  if MsgBox('If Zephyr HiFi Kit Server is running, this installer will close it now so the files can ' +
    'be replaced. Playback on this machine stops. Continue?', mbConfirmation, MB_YESNO) = IDNO then
  begin
    Result := 'Installation stopped: the server was left running.';
    Exit;
  end;
  StopServer;
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  DataDir: String;
begin
  if CurUninstallStep = usUninstall then
    StopServer;
  if CurUninstallStep = usPostUninstall then
  begin
    // Said out loud rather than assumed: the program files are gone, the library index is not, and
    // keeping or deleting it is the operator's call, not the uninstaller's.
    DataDir := ExpandConstant('{localappdata}\Zephyr-HiFi-Kit\data');
    MsgBox('Zephyr HiFi Kit Server was removed. Your database, covers, settings and terminal ' +
      'authorisation files were kept in:' + #13#10#13#10 + DataDir + #13#10#13#10 +
      'Delete that folder only if you are certain you no longer need the music library index it holds.',
      mbInformation, MB_OK);
  end;
end;
