# Starts TailBox.exe on a fresh config, checks the engine, a second launch, the
# tray menu and a clean quit, and saves screenshots. Runs in CI on windows-latest
# and on any Windows PC:
#   pwsh scripts/windows-smoke.ps1 -Exe dist\TailBox\TailBox.exe -Out shots
param([Parameter(Mandatory)][string]$Exe, [string]$Out = 'shots')
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms, System.Drawing
Add-Type @'
using System;
using System.Runtime.InteropServices;
public static class W {
  [DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern IntPtr FindWindow(string cls, string title);
  [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr h, uint msg, IntPtr w, IntPtr l);
}
'@

function Check($ok, $what) {
  if (-not $ok) { throw "FAIL  $what" }
  Write-Host "ok    $what"
}
function Wait-Until($secs, $what, [scriptblock]$cond) {
  $t = [Diagnostics.Stopwatch]::StartNew()
  while (-not (& $cond)) {
    if ($t.Elapsed.TotalSeconds -gt $secs) { throw "FAIL  $what (waited ${secs}s)" }
    Start-Sleep -Milliseconds 250
  }
  Write-Host ("ok    {0} ({1:n1}s)" -f $what, $t.Elapsed.TotalSeconds)
}
function Shot($name) {
  $b = [System.Windows.Forms.SystemInformation]::VirtualScreen
  $bmp = New-Object System.Drawing.Bitmap $b.Width, $b.Height
  [System.Drawing.Graphics]::FromImage($bmp).CopyFromScreen($b.Location, [System.Drawing.Point]::Empty, $b.Size)
  $bmp.Save((Join-Path $Out $name))
  Write-Host "      saved $name ($($b.Width)x$($b.Height))"
}
function Edge-Processes { @(Get-CimInstance Win32_Process -Filter "Name='msedge.exe'" | Where-Object CommandLine -like '*TailBox\edge*') }

New-Item -ItemType Directory -Force $Out | Out-Null
$cfg = Join-Path ([IO.Path]::GetTempPath()) ("tailbox-smoke-" + [guid]::NewGuid())
New-Item -ItemType Directory $cfg | Out-Null
$env:TAILBOX_CONFIG_DIR = $cfg
$env:TAILBOX_READY_FILE = Join-Path $cfg 'ready.txt'
$log = Join-Path $env:LOCALAPPDATA 'TailBox\engine.log'
$logStart = if (Test-Path $log) { (Get-Item $log).Length } else { 0 }
function Log-Tail {
  if (-not (Test-Path $log)) { return '' }
  $f = [IO.FileStream]::new($log, 'Open', 'Read', 'ReadWrite') # TailBox may still be writing it
  $f.Position = $logStart
  $text = [IO.StreamReader]::new($f, [Text.Encoding]::UTF8).ReadToEnd()
  $f.Close()
  $text
}
trap {
  Write-Host "$_"
  Shot 'failure.png'
  Write-Host "      TailBox.exe running: $(@(Get-Process TailBox -ErrorAction SilentlyContinue).Count)"
  Write-Host "      engine.log:`n$(Log-Tail)"
  exit 1
}

# Show every notification-area icon, so the screenshot can show TailBox's.
Set-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Explorer' EnableAutoTray 0 -Type DWord

$app = Start-Process $Exe -PassThru
$null = $app.Handle # keeps ExitCode readable after the process ends
Wait-Until 30 'engine wrote its URL' { Test-Path $env:TAILBOX_READY_FILE }
$url = [uri](Get-Content $env:TAILBOX_READY_FILE -Raw).Trim()
$base = $url.GetLeftPart('Authority')
$token = [regex]::Match($url.Query, 't=([^&]+)').Groups[1].Value
$auth = @{ Authorization = "Bearer $token" }
$st = Invoke-RestMethod "$base/api/status" -Headers $auth
Check ($null -ne $st.version -and $st.drives.Count -eq 0) "engine answers /api/status (version $($st.version), $($st.drives.Count) drives)"
Check (-not $app.HasExited) 'TailBox.exe is running'
Wait-Until 30 'hidden shell window exists' { [W]::FindWindow('TailBoxShell', [NullString]::Value) -ne [IntPtr]::Zero }

$second = Start-Process $Exe -PassThru -Wait
Check ($second.ExitCode -eq 0) "a second launch exits 0 (exit $($second.ExitCode))"
Check (@(Get-Process TailBox).Count -eq 1) 'one TailBox.exe is left'

Wait-Until 30 'Edge app window opened' { (Edge-Processes).Count -gt 0 }
Start-Sleep 8
foreach ($k in Get-ChildItem 'HKCU:\Control Panel\NotifyIconSettings' -ErrorAction SilentlyContinue) {
  if ((Get-ItemProperty $k.PSPath).ExecutablePath -like '*TailBox.exe') { Set-ItemProperty $k.PSPath IsPromoted 1 -Type DWord }
}
Stop-Process -Name explorer -Force # Explorer comes back and broadcasts TaskbarCreated; the icon must return
Start-Sleep 3
if (-not (Get-Process explorer -ErrorAction SilentlyContinue)) { Start-Process explorer }
Start-Sleep 8
Check (-not $app.HasExited) 'TailBox.exe survived an Explorer restart'
Shot 'desktop.png'

$h = [W]::FindWindow('TailBoxShell', [NullString]::Value)
$b = [System.Windows.Forms.SystemInformation]::VirtualScreen
$at = (($b.Height - 60) -shl 16) -bor ($b.Width - 120)
[W]::PostMessage($h, 0x8001, [IntPtr]$at, [IntPtr]0x7B) | Out-Null # the tray's right-click message (WM_CONTEXTMENU)
Start-Sleep 2
Shot 'menu.png'
[System.Windows.Forms.SendKeys]::SendWait('{ESC}')
Start-Sleep 1
$st = Invoke-RestMethod "$base/api/status" -Headers $auth
Check ($null -ne $st.version) 'engine still answers after the menu'

[W]::PostMessage($h, 0x0010, [IntPtr]0, [IntPtr]0) | Out-Null # WM_CLOSE, as taskkill sends
Wait-Until 40 'TailBox.exe quit' { $app.HasExited }
Check ($app.ExitCode -eq 0) "exit code 0 (got $($app.ExitCode))"
Wait-Until 15 'its Edge window closed' { (Edge-Processes).Count -eq 0 }
$tail = Log-Tail
Write-Host "      engine.log:`n$tail"
Check ($tail -match '엔진을 끝내는 중' -and $tail -match '=== engine stopped ===') 'engine shut down cleanly'
Check (-not $tail.Contains($token)) 'the log holds no token'
Remove-Item -Recurse -Force $cfg
