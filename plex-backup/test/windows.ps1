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

# a media drive of its own (a small virtual disk), so its letter can be changed
"create vdisk file=C:\media.vhdx maximum=300 type=expandable`nattach vdisk`ncreate partition primary`nformat fs=ntfs quick label=Media`nassign letter=M" | Set-Content C:\dp.txt
diskpart /s C:\dp.txt | Select-Object -Last 2; Start-Sleep 3
$media = 'M:\Media\Movies'; New-Item -ItemType Directory "$media\Test Film (2000)" -Force | Out-Null; Set-Content "$media\Test Film (2000)\Test Film (2000).mkv" 'not a real film'
'--- self-test with no library'; & $pb selftest; Check 'self-test, empty Plex' ($LASTEXITCODE -eq 0) "exit $LASTEXITCODE"
# Plex only creates a library for a signed-in account, so add one to its database with its own SQLite
StopPlex; $sql = Join-Path (Split-Path $pms) 'Plex SQLite.exe'
& $sql $db "INSERT INTO library_sections(name,section_type,language,agent,scanner,uuid) VALUES('Movies',1,'en-US','tv.plex.agents.movie','Plex Movie','11111111-2222-3333-4444-555555555555'); INSERT INTO section_locations(library_section_id,root_path,available) SELECT id,'$media',1 FROM library_sections WHERE name='Movies';"
Check 'library added' ($LASTEXITCODE -eq 0)
Start-Process $pms; Check 'Plex accepts the library' ((Identity) -eq $id)
'--- self-test'; & $pb selftest; Check 'self-test' ($LASTEXITCODE -eq 0) "exit $LASTEXITCODE"
'--- backup while Plex runs'; $o = & $pb backup -dest $dest | Out-String; $o; Check 'backup' ($LASTEXITCODE -eq 0) "exit $LASTEXITCODE"
Check 'first backup copies the artwork before Plex stops' ($o.IndexOf('while Plex keeps running') -ge 0 -and $o.IndexOf('while Plex keeps running') -lt $o.IndexOf('Stopping Plex') -and (Test-Path "$dest\Logs\first-copy_*.log"))
Get-ChildItem $dest | Format-Table Name, Length | Out-String
$m = Get-Content "$dest\backup-manifest.json" -Raw | ConvertFrom-Json; $m | Out-String
Check 'database verified by Plex''s own SQLite' ($m.Verified -eq $true) $m.Integrity
Check 'Plex restarted by itself' ((Identity) -eq $id)
$dm = Get-Content "$dest\DriveMap.json" -Raw | ConvertFrom-Json; Check 'library folder recorded' (@($dm.Libraries | Where-Object Path -eq $media).Count -eq 1) (Get-Content "$dest\DriveMap.json" -Raw)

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
  Start-Sleep 20 # the task is over: Plex must not have ended with it
  Check 'Plex still runs after the weekly task' ((Identity) -eq $id)
  $pr = @(Get-Process 'Plex Media Server' -ErrorAction SilentlyContinue)[0].PriorityClass
  Check 'Plex runs at normal priority after the weekly task' ($pr -eq 'Normal') "priority $pr"
}
& $pb unschedule; Check 'unschedule' (-not (Get-ScheduledTask | Where-Object { $_.Actions.Execute -match 'PlexBackup' }))
'--- check'; & $pb check -dest $dest; Check 'check, nothing changed' ($LASTEXITCODE -eq 0) "exit $LASTEXITCODE"

'--- folder names that need care'
& $pb backup -dest 'C:\Plex [Bak]' | Select-Object -Last 2; Check 'backup to a folder with [ ]' ($LASTEXITCODE -eq 0) "exit $LASTEXITCODE"
& $pb restore -dest 'C:\Plex [Bak]' -yes | Select-Object -Last 3; Check 'restore from a folder with [ ]' ($LASTEXITCODE -eq 0 -and (Identity) -eq $id) "exit $LASTEXITCODE"
& $pb schedule -dest 'M:\' -day 7 -time 04:00 | Out-Null
$ta = (Get-ScheduledTask | Where-Object { $_.Actions.Execute -match 'PlexBackup' }).Actions.Arguments
Check 'weekly task to a whole drive is quoted properly' ($ta -match '-dest "M:\\\\" -keep') $ta
& $pb unschedule | Out-Null

'--- the PC dies in the middle of a restore'
$pad = "$dest\Data\Metadata\Pad"; New-Item -ItemType Directory $pad -Force | Out-Null
1..6000 | ForEach-Object { [IO.File]::WriteAllText("$pad\$_.txt", 'x') } # so the copy takes a while
$asides = { @(Get-ChildItem $env:LOCALAPPDATA -Directory -Filter 'Plex Media Server.before-restore-*').Count }; $n0 = & $asides
[IO.File]::WriteAllText("$data\newer-than-backup.txt", 'keep me')
$p = Start-Process $pb "restore -dest `"$dest`" -yes" -PassThru -WindowStyle Hidden
for ($i = 0; $i -lt 3000 -and (& $asides) -eq $n0; $i++) { Start-Sleep -Milliseconds 20 }
$req = powercfg /requests | Out-String
taskkill /T /F /PID $p.Id | Out-Null; Get-Process robocopy -ErrorAction SilentlyContinue | Stop-Process -Force; Start-Sleep 2
Check 'Windows is kept awake during the work' ($req -match 'PlexBackup') $req
Check 'restore was cut off half way' ((Test-Path "$dest\RESTORE-UNFINISHED.json") -and -not (Test-Path "$data\newer-than-backup.txt"))
$o = & $pb backup -dest $dest | Out-String; Check 'no backup of a half-restored Plex' ($LASTEXITCODE -ne 0 -and $o -match 'cut off') $o
$other = Start-Process notepad -PassThru; Start-Sleep 2 # the dead run's process number now belongs to another program
$lock = "$dest\backup.lock"; $had = Test-Path $lock
[IO.File]::WriteAllText($lock, "pid $($other.Id), computer $env:COMPUTERNAME, started $((Get-Date).AddHours(-1).ToString('yyyy-MM-dd HH:mm:ss'))`r`n")
Check 'the cut left its lock behind' $had
$o = & $pb undo-restore -dest $dest -yes | Out-String; Stop-Process $other -Force; Check 'undo after the cut' ($LASTEXITCODE -eq 0) $o
Check 'library from before the restore is back' ((Test-Path "$data\newer-than-backup.txt") -and -not (Test-Path "$data\Metadata\Pad") -and -not (Test-Path "$dest\RESTORE-UNFINISHED.json"))
Check 'same Plex server after the undo' ((Identity) -eq $id)
Remove-Item "$data\newer-than-backup.txt"
& $pb backup -dest $dest | Select-Object -Last 1; Check 'backups work again after the undo' ($LASTEXITCODE -eq 0)

'--- a USB disk (exFAT), which rounds file times'
"create vdisk file=C:\usb.vhdx maximum=4000 type=expandable`nattach vdisk`ncreate partition primary`nformat fs=exfat quick label=USB`nassign letter=Q" | Set-Content C:\dq.txt
diskpart /s C:\dq.txt | Select-Object -Last 2; Start-Sleep 3
$many = "$data\Metadata\Many"; New-Item -ItemType Directory $many -Force | Out-Null
1..400 | ForEach-Object { [IO.File]::WriteAllText("$many\$_.txt", 'x') }
& $pb backup -dest 'Q:\PlexBackup' | Select-Object -Last 1; Check 'backup to an exFAT disk' ($LASTEXITCODE -eq 0) "exit $LASTEXITCODE"
function WouldCopy($opt) { $l = robocopy $many 'Q:\PlexBackup\Data\Metadata\Many' /MIR /XJ /L /NJH /NFL /NDL /NP $opt | Out-String; if ($l -match 'Files :\s+\d+\s+(\d+)') { [int]$Matches[1] } else { -1 } }
$strict = WouldCopy '/R:1'; $fft = WouldCopy '/FFT'; "unchanged files that would be copied again: $strict before, $fft now"
Check 'unchanged files are not copied again to an exFAT disk' ($fft -eq 0) "$fft of 400"
Remove-Item $many -Recurse -Force

'--- a folder moved to another disk with a junction'
New-Item -ItemType Directory 'M:\Moved' -Force | Out-Null; $jn = Join-Path $data 'LinkedTest'
New-Item -ItemType Junction -Path $jn -Target 'M:\Moved' | Out-Null
$o = & $pb backup -dest $dest | Out-String; $m = Get-Content "$dest\backup-manifest.json" -Raw | ConvertFrom-Json
Check 'junction is reported, not called complete' ($LASTEXITCODE -eq 0 -and $o -match 'NOT COMPLETE' -and -not $m.Verified -and @($m.NotIncluded) -contains 'LinkedTest') $o
[IO.Directory]::Delete($jn)

'--- the whole Plex folder moved elsewhere, with a junction in its place'
StopPlex; Move-Item $data 'C:\PlexMoved'; New-Item -ItemType Junction -Path $data -Target 'C:\PlexMoved' | Out-Null
$o = & $pb backup -dest $dest -norestart | Out-String; $m = Get-Content "$dest\backup-manifest.json" -Raw | ConvertFrom-Json
Check 'backup through the junction is complete' ($LASTEXITCODE -eq 0 -and $m.Verified -and (Test-Path "$dest\Data\Plug-in Support\Databases\com.plexapp.plugins.library.db")) $o
$o = & $pb restore -dest $dest -yes -norestart | Out-String
Check 'restore says that the library moves' ($LASTEXITCODE -eq 0 -and $o -match 'is a link to' -and $o -match 'PlexMoved') $o
Check 'restore made a normal folder, old files kept' (-not (Get-Item $data -Force).LinkType -and (Test-Path "$data\Plug-in Support\Databases\com.plexapp.plugins.library.db") -and (Test-Path 'C:\PlexMoved\Plug-in Support\Databases\com.plexapp.plugins.library.db'))
Get-Item "$data.before-restore-*" -Force -ErrorAction SilentlyContinue | Where-Object LinkType | ForEach-Object { [IO.Directory]::Delete($_.FullName) }

'--- another Plex server must not replace this backup'
StopPlex; $was = (Get-ItemProperty $key).ProcessedMachineIdentifier; $regs = @(Get-ChildItem "$dest\Registry").Count
Check 'Plex has a server id in the registry' ([bool]$was)
Set-ItemProperty $key ProcessedMachineIdentifier 'ffffffffffffffffffffffffffffffffffffffff'
$o = & $pb backup -dest $dest -norestart | Out-String
Check 'other server refused' ($LASTEXITCODE -ne 0 -and $o -match 'another Plex server' -and @(Get-ChildItem "$dest\Registry").Count -eq $regs) $o
Set-ItemProperty $key ProcessedMachineIdentifier $was
& $pb backup -dest $dest | Select-Object -Last 1; Check 'own server accepted again' ($LASTEXITCODE -eq 0)

'--- the media drive comes back as X: (moved to a new PC)'
StopPlex; Get-Partition -DriveLetter M | Set-Partition -NewDriveLetter X; Start-Sleep 3
Check 'drive is now X:' ((Test-Path 'X:\Media\Movies') -and -not (Test-Path 'M:\Media'))
$o = & $pb check -dest $dest | Out-String; $o; Check 'check notices it' ($o -match 'X:' -and $o -notmatch 'All drives and folders match') 
$o = & $pb fix -dest $dest -yes | Out-String; $o; Check 'fix puts M: back' ((Test-Path $media) -and -not (Test-Path 'X:\Media')) "exit $LASTEXITCODE"
& $pb check -dest $dest | Out-Null; Check 'check is happy again' ($LASTEXITCODE -eq 0)

'--- a damaged database must never replace a good backup'
$mapHash = (Get-FileHash "$dest\DriveMap.json").Hash; $good = (Get-ChildItem "$dest\Versions" -Filter 'PlexDB_*').Name -join ','; $h = (Get-FileHash "$dest\Data\Plug-in Support\Databases\com.plexapp.plugins.library.db").Hash
$b = [IO.File]::ReadAllBytes($db); for ($i = 4096; $i -lt [Math]::Min($b.Length, 200000); $i++) { $b[$i] = 0x5A }; Copy-Item $db "$env:TEMP\good.db"; [IO.File]::WriteAllBytes($db, $b)
$o = & $pb backup -dest $dest -norestart | Out-String; $code = $LASTEXITCODE; $o
Check 'damaged database refused' ($code -ne 0) "exit $code"
Check 'good backup untouched' ((Get-FileHash "$dest\DriveMap.json").Hash -eq $mapHash -and ((Get-ChildItem "$dest\Versions" -Filter 'PlexDB_*').Name -join ',') -eq $good -and (Get-FileHash "$dest\Data\Plug-in Support\Databases\com.plexapp.plugins.library.db").Hash -eq $h)
$p = Start-Process $pb "backup -dest $dest -norestart -notify" -PassThru; $title = ''
for ($i = 0; $i -lt 30 -and -not $title; $i++) { Start-Sleep 1; $p.Refresh(); $title = $p.MainWindowTitle }
Check 'failed weekly backup shows an alert' ($title -match 'Plex Backup') "title '$title'"
Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue
Copy-Item "$env:TEMP\good.db" $db -Force; & $pb backup -dest $dest -norestart | Select-Object -Last 2; Check 'works again once repaired' ($LASTEXITCODE -eq 0)

'--- the window'
$ui = Start-Process $pb -PassThru; Start-Sleep 8
$edge = Get-CimInstance Win32_Process -Filter "Name='msedge.exe'" | Where-Object CommandLine -match '--app=http://127\.0\.0\.1' | Select-Object -First 1
Check 'opens its window in Edge' ([bool]$edge)
if ($edge) { $u = [regex]::Match($edge.CommandLine, '--app="?(http://127\.0\.0\.1[^" ]+)').Groups[1].Value; try { $r = Invoke-WebRequest $u -UseBasicParsing -TimeoutSec 10; Check 'window page loads' ($r.StatusCode -eq 200 -and $r.Content -match 'Plex Backup') } catch { Check 'window page loads' $false $_ } }
Get-Process msedge, PlexBackup -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
StopPlex
"`n$script:fails check(s) failed"
exit [int]($script:fails -gt 0)
