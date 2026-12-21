# Runs only on a disposable machine: it damages and restores a real Plex install.
if (-not $env:GITHUB_ACTIONS) { throw 'This test wipes Plex data. It runs only on a GitHub Actions machine.' }
$ErrorActionPreference = 'Continue'
$pb = 'C:\pb\PlexBackup.exe'; $dest = 'C:\PlexBak'; $key = 'HKCU:\Software\Plex, Inc.\Plex Media Server'
$script:fails = 0
function Check($name, $ok, $info = '') { if ($ok) { "PASS  $name" } else { "FAIL  $name  $info"; $script:fails++ } }
function Identity { for ($i = 0; $i -lt 60; $i++) { try { return ([xml](Invoke-WebRequest http://127.0.0.1:32400/identity -UseBasicParsing -TimeoutSec 3).Content).MediaContainer.machineIdentifier } catch { Start-Sleep 2 } }; return '' }
function StopPlex { Get-Process 'Plex*' -ErrorAction SilentlyContinue | Where-Object Name -ne 'PlexBackup' | Stop-Process -Force -ErrorAction SilentlyContinue; Start-Sleep 3 }
$pms = @("$env:ProgramFiles\Plex\Plex Media Server\Plex Media Server.exe", "${env:ProgramFiles(x86)}\Plex\Plex Media Server\Plex Media Server.exe") | Where-Object { Test-Path $_ } | Select-Object -First 1
Check 'Plex is installed' ([bool]$pms)
StopPlex; Start-Process $pms
$id = Identity
Check 'Plex runs and answers' ($id -ne '') $id
$data = Join-Path $env:LOCALAPPDATA 'Plex Media Server'
$db = Join-Path $data 'Plug-in Support\Databases\com.plexapp.plugins.library.db'
for ($i = 0; $i -lt 30 -and -not (Test-Path $db); $i++) { Start-Sleep 2 }
Check 'Plex made its database' (Test-Path $db) $db
"Plex $((Get-Item $pms).VersionInfo.ProductVersion), id $id"
Get-ItemProperty $key | Out-String

'--- self-test'; & $pb selftest; Check 'self-test' ($LASTEXITCODE -eq 0) "exit $LASTEXITCODE"
'--- backup while Plex runs'; & $pb backup -dest $dest; Check 'backup' ($LASTEXITCODE -eq 0) "exit $LASTEXITCODE"
Get-ChildItem $dest | Format-Table Name, Length | Out-String
$m = Get-Content "$dest\backup-manifest.json" -Raw | ConvertFrom-Json; $m | Out-String
Check 'database verified by Plex''s own SQLite' ($m.Verified -eq $true) $m.Integrity
Check 'Plex restarted by itself' ((Identity) -eq $id)

'--- damage: Preferences, database and registry'
StopPlex
Set-Content (Join-Path $data 'marker-after-backup.txt') 'x'
Remove-Item $db -Force; Remove-Item $key -Recurse -Force
Check 'damage done' (-not (Test-Path $db) -and -not (Test-Path $key))
# restore needs a database in the live folder only in the backup, so an emptied Plex must still be restorable
'--- restore'; & $pb restore -dest $dest -yes -norestart; Check 'restore' ($LASTEXITCODE -eq 0) "exit $LASTEXITCODE"
Check 'database is back' (Test-Path $db); Check 'registry is back' (Test-Path $key)
Check 'later file is gone from the live folder' (-not (Test-Path (Join-Path $data 'marker-after-backup.txt')))
Check 'damaged folder kept aside' (@(Get-ChildItem $env:LOCALAPPDATA -Directory -Filter 'Plex Media Server.before-restore-*').Count -eq 1)
Start-Process $pms; $id2 = Identity
Check 'same Plex server after restore' ($id2 -eq $id) "$id -> $id2"

'--- second backup, then weekly task'
& $pb backup -dest $dest; Check 'second backup' ($LASTEXITCODE -eq 0) "exit $LASTEXITCODE"
& $pb schedule -dest $dest -day 7 -time 04:00; Check 'schedule' ($LASTEXITCODE -eq 0) "exit $LASTEXITCODE"
$t = Get-ScheduledTask | Where-Object { $_.Actions.Execute -match 'PlexBackup' }
Check 'task exists in Task Scheduler' ([bool]$t)
if ($t) {
  $t | Select-Object TaskPath, TaskName, State | Out-String; $t.Actions | Format-List Execute, Arguments | Out-String
  $before = (Get-Item "$dest\backup-manifest.json").LastWriteTime
  Start-ScheduledTask -TaskPath $t.TaskPath -TaskName $t.TaskName
  for ($i = 0; $i -lt 60; $i++) { Start-Sleep 3; $i2 = Get-ScheduledTaskInfo -TaskPath $t.TaskPath -TaskName $t.TaskName; if ($i2.LastRunTime.Year -gt 2000 -and (Get-ScheduledTask -TaskPath $t.TaskPath -TaskName $t.TaskName).State -ne 'Running') { break } }
  Check 'Windows ran the weekly backup' ((Get-Item "$dest\backup-manifest.json").LastWriteTime -gt $before -and $i2.LastTaskResult -eq 0) "result $($i2.LastTaskResult)"
}
& $pb unschedule; Check 'unschedule' (-not (Get-ScheduledTask | Where-Object { $_.Actions.Execute -match 'PlexBackup' }))
'--- check'; & $pb check -dest $dest; "exit $LASTEXITCODE"

'--- the window'
$ui = Start-Process $pb -PassThru; Start-Sleep 8
$edge = Get-CimInstance Win32_Process -Filter "Name='msedge.exe'" | Where-Object CommandLine -match '--app=http://127\.0\.0\.1' | Select-Object -First 1
Check 'opens its window in Edge' ([bool]$edge)
if ($edge) { $u = [regex]::Match($edge.CommandLine, '--app="?(http://127\.0\.0\.1[^" ]+)').Groups[1].Value; try { $r = Invoke-WebRequest $u -UseBasicParsing -TimeoutSec 10; Check 'window page loads' ($r.StatusCode -eq 200 -and $r.Content -match 'Plex Backup') } catch { Check 'window page loads' $false $_ } }
Get-Process msedge, PlexBackup -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
StopPlex
"`n$script:fails check(s) failed"
exit [int]($script:fails -gt 0)
