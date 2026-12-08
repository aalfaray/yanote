; yanote installer (Go/Wails build).
;
; Per user, never asks for administrator rights: installs to %LOCALAPPDATA%\Programs\yanote,
; writes only to HKCU and the user's Start menu / desktop. Replaces an older Electron install in
; the same folder (its uninstaller runs silently first; notes and settings in %APPDATA%\yanote stay).
;
; makensis /DVERSION=1.2.3 /DSTAGE=<folder with yanote.exe and codex\> /DOUTFILE=<setup.exe> yanote.nsi
;
; Silent update (from yanote itself or the old Electron updater): yanote-Setup.exe /S --force-run

Unicode true
ManifestDPIAware true
RequestExecutionLevel user
SetCompressor /SOLID lzma

!ifndef VERSION
  !error "VERSION is required"
!endif
!ifndef STAGE
  !error "STAGE is required"
!endif
!ifndef OUTFILE
  !define OUTFILE "yanote-Setup-${VERSION}.exe"
!endif

!define APPNAME "yanote"
!define EXE "yanote.exe"
!define UNINSTKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\yanote"
; The Electron build's uninstall entry (electron-builder: UUID v5 of the appId com.yanote.app)
!define ELECTRON_GUID "53fa8763-274a-5604-acaa-5176dd50ff51"
!define ELECTRON_UNINSTKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\${ELECTRON_GUID}"

Name "${APPNAME}"
OutFile "${OUTFILE}"
InstallDir "$LOCALAPPDATA\Programs\${APPNAME}"
InstallDirRegKey HKCU "${UNINSTKEY}" "InstallLocation"
BrandingText "${APPNAME} ${VERSION}"
VIProductVersion "${VERSION}.0"
VIAddVersionKey "ProductName" "${APPNAME}"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "FileDescription" "${APPNAME} installer"
VIAddVersionKey "CompanyName" "aalfaray"
VIAddVersionKey "LegalCopyright" "MIT"

!include "MUI2.nsh"
!include "FileFunc.nsh"
!include "LogicLib.nsh"

!define MUI_ICON "${STAGE}\icon.ico"
!define MUI_UNICON "${STAGE}\icon.ico"
!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_RUN "$INSTDIR\${EXE}"

!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "Spanish"
!insertmacro MUI_LANGUAGE "English"

LangString CloseApp ${LANG_SPANISH} "yanote está abierto. Ciérralo y pulsa Aceptar para continuar."
LangString CloseApp ${LANG_ENGLISH} "yanote is running. Close it and press OK to continue."
LangString OpenWith ${LANG_SPANISH} "Abrir con yanote"
LangString OpenWith ${LANG_ENGLISH} "Open with yanote"

; ---- "Abrir con yanote" in Explorer's right-click menu (per user) ----
!macro MenuEntry KEY ARG
  WriteRegStr HKCU "Software\Classes\${KEY}\shell\yanote" "" "$(OpenWith)"
  WriteRegStr HKCU "Software\Classes\${KEY}\shell\yanote" "Icon" '"$INSTDIR\${EXE}",0'
  WriteRegStr HKCU "Software\Classes\${KEY}\shell\yanote\command" "" '"$INSTDIR\${EXE}" "${ARG}"'
!macroend

!macro RemoveMenuEntries
  DeleteRegKey HKCU "Software\Classes\Directory\shell\yanote"
  DeleteRegKey HKCU "Software\Classes\Directory\Background\shell\yanote"
  DeleteRegKey HKCU "Software\Classes\Drive\shell\yanote"
  DeleteRegKey HKCU "Software\Classes\SystemFileAssociations\.md\shell\yanote"
  DeleteRegKey HKCU "Software\Classes\SystemFileAssociations\.markdown\shell\yanote"
!macroend

; Waits for yanote to close (an update quits it right before running us); asks when interactive.
Function WaitForAppClosed
  StrCpy $1 0
  ${Do}
    nsExec::ExecToStack 'cmd /c tasklist /FI "IMAGENAME eq ${EXE}" /NH | find /I "${EXE}"'
    Pop $0
    ${If} $0 != 0
      Return
    ${EndIf}
    IntOp $1 $1 + 1
    ${If} $1 > 20
      ${If} ${Silent}
        nsExec::Exec 'taskkill /IM ${EXE} /F'
        Sleep 500
        Return
      ${EndIf}
      MessageBox MB_OKCANCEL|MB_ICONEXCLAMATION "$(CloseApp)" IDOK +2
      Abort
      StrCpy $1 0
    ${EndIf}
    Sleep 250
  ${Loop}
FunctionEnd

Function .onInit
  ; Spanish UI unless Windows is in another language
  System::Call 'kernel32::GetUserDefaultUILanguage() i .r0'
  IntOp $0 $0 & 0x3FF
  ${If} $0 == 0x0A
    StrCpy $LANGUAGE ${LANG_SPANISH}
  ${Else}
    StrCpy $LANGUAGE ${LANG_ENGLISH}
  ${EndIf}
FunctionEnd

Section "yanote" SecMain
  SetShellVarContext current
  Call WaitForAppClosed

  ; An older Electron install in this folder: run its uninstaller first (it keeps the user data)
  ${If} ${FileExists} "$INSTDIR\Uninstall yanote.exe"
    ExecWait '"$INSTDIR\Uninstall yanote.exe" /currentuser /S _?=$INSTDIR'
    Delete "$INSTDIR\Uninstall yanote.exe"
    RMDir /r "$INSTDIR\resources"
    RMDir /r "$INSTDIR\locales"
    DeleteRegKey HKCU "${ELECTRON_UNINSTKEY}"
  ${EndIf}

  SetOutPath "$INSTDIR"
  ; The previous version's Codex folder may hold files this one doesn't ship
  RMDir /r "$INSTDIR\codex"
  File "${STAGE}\${EXE}"
  File "${STAGE}\icon.ico"
  !ifdef WITH_CODEX
    File /r "${STAGE}\codex"
  !endif
  WriteUninstaller "$INSTDIR\uninstall.exe"

  CreateShortCut "$SMPROGRAMS\${APPNAME}.lnk" "$INSTDIR\${EXE}" "" "$INSTDIR\${EXE}" 0
  ${IfNot} ${Silent}
    CreateShortCut "$DESKTOP\${APPNAME}.lnk" "$INSTDIR\${EXE}" "" "$INSTDIR\${EXE}" 0
  ${ElseIf} ${FileExists} "$DESKTOP\${APPNAME}.lnk"
    ; an update keeps the user's choice: refresh the existing shortcut only
    CreateShortCut "$DESKTOP\${APPNAME}.lnk" "$INSTDIR\${EXE}" "" "$INSTDIR\${EXE}" 0
  ${EndIf}

  !insertmacro MenuEntry "Directory" "%1"
  !insertmacro MenuEntry "Directory\Background" "%V"
  !insertmacro MenuEntry "Drive" "%1"
  !insertmacro MenuEntry "SystemFileAssociations\.md" "%1"
  !insertmacro MenuEntry "SystemFileAssociations\.markdown" "%1"

  WriteRegStr HKCU "${UNINSTKEY}" "DisplayName" "${APPNAME}"
  WriteRegStr HKCU "${UNINSTKEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINSTKEY}" "Publisher" "aalfaray"
  WriteRegStr HKCU "${UNINSTKEY}" "DisplayIcon" "$INSTDIR\${EXE}"
  WriteRegStr HKCU "${UNINSTKEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTKEY}" "URLInfoAbout" "https://aalfaray.github.io/yanote/"
  WriteRegStr HKCU "${UNINSTKEY}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKCU "${UNINSTKEY}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINSTKEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTKEY}" "NoRepair" 1
  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  IntFmt $0 "0x%08X" $0
  WriteRegDWORD HKCU "${UNINSTKEY}" "EstimatedSize" "$0"

  ; Updates reopen yanote by themselves
  ${GetParameters} $0
  ClearErrors
  ${GetOptions} $0 "--force-run" $1
  ${IfNot} ${Errors}
    Exec '"$INSTDIR\${EXE}"'
  ${EndIf}
SectionEnd

Section "Uninstall"
  SetShellVarContext current
  nsExec::Exec 'taskkill /IM ${EXE} /F'
  Sleep 300
  Delete "$INSTDIR\${EXE}"
  Delete "$INSTDIR\icon.ico"
  RMDir /r "$INSTDIR\codex"
  Delete "$INSTDIR\uninstall.exe"
  RMDir "$INSTDIR"
  Delete "$SMPROGRAMS\${APPNAME}.lnk"
  Delete "$DESKTOP\${APPNAME}.lnk"
  !insertmacro RemoveMenuEntries
  DeleteRegKey HKCU "Software\Classes\AppUserModelId\com.yanote.app"
  DeleteRegKey HKCU "Software\Classes\yanote"
  DeleteRegKey HKCU "${UNINSTKEY}"
  ; Notes, settings and logs in %APPDATA%\yanote are kept
SectionEnd
