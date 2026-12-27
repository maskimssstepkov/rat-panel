@echo off
setlocal
if "%~1"=="" (
  echo Usage: build.bat ^<server-url^> [agent-token]
  echo Example: build.bat https://rat-panel.onrender.com mytoken
  exit /b 1
)
set "SERVER=%~1"
set "TOKEN=%~2"
if "%TOKEN%"=="" set "TOKEN=rat-token-123"
if not exist dist mkdir dist

set "CGO_ENABLED=0"
set "GOOS=windows"
set "GOARCH=amd64"
go build -trimpath -ldflags "-s -w -H windowsgui -X main.defaultServer=%SERVER% -X main.defaultToken=%TOKEN%" -o dist\rat-windows-x64.exe .\cmd\agent
if errorlevel 1 exit /b 1
set "GOARCH=386"
go build -trimpath -ldflags "-s -w -H windowsgui -X main.defaultServer=%SERVER% -X main.defaultToken=%TOKEN%" -o dist\rat-windows-x86.exe .\cmd\agent
if errorlevel 1 exit /b 1

echo.
echo Done:
echo   dist\rat-windows-x64.exe
echo   dist\rat-windows-x86.exe
echo Server: %SERVER%
