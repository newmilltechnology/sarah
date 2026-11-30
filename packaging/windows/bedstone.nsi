; Bedstone installer (NSIS 3.13). Built by build-installer.ps1, which stages
; every file under stage\ first; this script only packs and runs them.
;
; Installs, for every user of the machine (needs administrator rights):
;   $PROGRAMFILES64\Bedstone      Bedstone.exe (the window), bedstone-server.exe,
;                                 bedstone-setup.exe, pgsql\ (PostgreSQL 18.6,
;                                 the EnterpriseDB binaries as shipped)
;   C:\ProgramData\Bedstone       written by bedstone-setup: the private
;                                 database, its configuration, the local
;                                 certificate and the synthetic logins
; Two Windows services: BedstoneDB (PostgreSQL, NetworkService) and
; BedstoneServer (the server, its own account NT SERVICE\BedstoneServer,
; the only non-administrator that can read the configuration and the
; certificate key).
; Synthetic data only. The uninstaller removes the program and the database
; service and keeps C:\ProgramData\Bedstone, so no record is lost by it.

Unicode true
!include "MUI2.nsh"
!include "LogicLib.nsh"
!include "x64.nsh"

!ifndef VERSION
  !define VERSION "0.1.0"
!endif
!ifndef PRODUCT
  !define PRODUCT "Bedstone"
!endif
!ifndef OUTFILE
  !define OUTFILE "out\Bedstone-Setup-${VERSION}.exe"
!endif

Name "${PRODUCT}"
OutFile "${OUTFILE}"
InstallDir "$PROGRAMFILES64\Bedstone"
RequestExecutionLevel admin
SetCompressor /SOLID lzma
ShowInstDetails show

VIProductVersion "${VERSION}.0"
VIAddVersionKey "ProductName" "${PRODUCT}"
VIAddVersionKey "CompanyName" "New Mill Technology"
VIAddVersionKey "FileDescription" "Bedstone installer (synthetic data)"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "LegalCopyright" "New Mill Technology"

!define MUI_ABORTWARNING
!define MUI_WELCOMEPAGE_TITLE "${PRODUCT} (synthetic data)"
!define MUI_WELCOMEPAGE_TEXT "This installs Bedstone with its own private database on this computer.$\r$\n$\r$\nThis build holds synthetic data only. Do not enter real client information.$\r$\n$\r$\nSetup takes a minute or two."
!define MUI_FINISHPAGE_TEXT "Bedstone is installed.$\r$\n$\r$\nThe sign-in details for the synthetic clinic are in:$\r$\nC:\ProgramData\Bedstone\synthetic-logins.txt$\r$\n$\r$\nPrint the recovery sheet now, lock it away, then delete the file (administrators only):$\r$\nC:\ProgramData\Bedstone\admin\recovery-sheet.txt$\r$\n$\r$\nThen choose a backup folder in Bedstone (Backup page, as the admin)."
!define MUI_FINISHPAGE_RUN "$INSTDIR\Bedstone.exe"
!define MUI_FINISHPAGE_RUN_TEXT "Open Bedstone"
!define MUI_FINISHPAGE_SHOWREADME "C:\ProgramData\Bedstone\synthetic-logins.txt"
!define MUI_FINISHPAGE_SHOWREADME_TEXT "Show the synthetic sign-in details"

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

Function .onInit
  ${IfNot} ${RunningX64}
    MessageBox MB_ICONSTOP "Bedstone needs 64-bit Windows."
    Abort
  ${EndIf}
  SetRegView 64
FunctionEnd

Section "Bedstone" SecMain
  SetShellVarContext all
  SetOutPath "$INSTDIR"
  ; A running window or server would hold its files open. An upgrade stops
  ; the server service; setup starts it again.
  nsExec::Exec 'taskkill /F /IM Bedstone.exe'
  Pop $0
  nsExec::Exec 'sc.exe stop BedstoneServer'
  Pop $0
  ; The database service holds the bundled PostgreSQL files open; setup
  ; starts it again.
  nsExec::Exec 'sc.exe stop BedstoneDB'
  Pop $0
  Sleep 5000

  File "stage\Bedstone.exe"
  File "stage\bedstone-server.exe"
  File "stage\bedstone-setup.exe"
  File "stage\MicrosoftEdgeWebview2Setup.exe"
  File /r "stage\pgsql"

  ; WebView2: Windows 11 has it; install it only where it is missing.
  ReadRegStr $1 HKLM "SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}" "pv"
  ${If} $1 == ""
  ${OrIf} $1 == "0.0.0.0"
    DetailPrint "Installing the WebView2 runtime"
    ExecWait '"$INSTDIR\MicrosoftEdgeWebview2Setup.exe" /silent /install' $0
  ${EndIf}

  DetailPrint "Setting up the private database (this takes a minute)"
  nsExec::ExecToLog '"$INSTDIR\bedstone-setup.exe" install -pg "$INSTDIR\pgsql" -data "$APPDATA\Bedstone" -server "$INSTDIR\bedstone-server.exe"'
  Pop $0
  ${If} $0 != "0"
    MessageBox MB_ICONSTOP "Database setup failed (step shown above). Nothing was lost; run the installer again, or send New Mill the last lines above."
    Abort
  ${EndIf}

  CreateDirectory "$SMPROGRAMS\Bedstone"
  CreateShortcut "$SMPROGRAMS\Bedstone\Bedstone.lnk" "$INSTDIR\Bedstone.exe"
  CreateShortcut "$SMPROGRAMS\Bedstone\Synthetic sign-in details.lnk" "$APPDATA\Bedstone\synthetic-logins.txt"
  CreateShortcut "$DESKTOP\Bedstone.lnk" "$INSTDIR\Bedstone.exe"

  WriteUninstaller "$INSTDIR\Uninstall Bedstone.exe"
  WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\Bedstone" "DisplayName" "${PRODUCT} (synthetic data)"
  WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\Bedstone" "DisplayVersion" "${VERSION}"
  WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\Bedstone" "Publisher" "New Mill Technology"
  WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\Bedstone" "UninstallString" '"$INSTDIR\Uninstall Bedstone.exe"'
  WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\Bedstone" "InstallLocation" "$INSTDIR"
  WriteRegDWORD HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\Bedstone" "NoModify" 1
  WriteRegDWORD HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\Bedstone" "NoRepair" 1
SectionEnd

Function un.onInit
  SetRegView 64
FunctionEnd

Section "Uninstall"
  SetShellVarContext all
  nsExec::Exec 'taskkill /F /IM Bedstone.exe'
  Pop $0
  nsExec::Exec 'taskkill /F /IM bedstone-server.exe'
  Pop $0
  nsExec::ExecToLog '"$INSTDIR\bedstone-setup.exe" uninstall -pg "$INSTDIR\pgsql" -data "$APPDATA\Bedstone"'
  Pop $0
  Delete "$DESKTOP\Bedstone.lnk"
  RMDir /r "$SMPROGRAMS\Bedstone"
  RMDir /r "$INSTDIR\pgsql"
  Delete "$INSTDIR\Bedstone.exe"
  Delete "$INSTDIR\bedstone-server.exe"
  Delete "$INSTDIR\bedstone-setup.exe"
  Delete "$INSTDIR\MicrosoftEdgeWebview2Setup.exe"
  Delete "$INSTDIR\Uninstall Bedstone.exe"
  RMDir "$INSTDIR"
  DeleteRegKey HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\Bedstone"
  DetailPrint "The data folder C:\ProgramData\Bedstone was kept."
SectionEnd
