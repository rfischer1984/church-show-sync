# Tries the installer the way a church uses it: a new server, another person on the same computer,
# an update, going back, a repair, uninstalling, and installing it again.
# Usage: tools/windows/try-installer.ps1 -Before <file.msi> -Now <file.msi>
# Needs an administrator, and a computer without the server: it changes the computer it runs on.
param([Parameter(Mandatory)][string]$Before, [Parameter(Mandatory)][string]$Now)
$ErrorActionPreference = 'Stop'
$Before = (Resolve-Path $Before).Path; $Now = (Resolve-Path $Now).Path
$site = 'http://127.0.0.1:8099'
$data = Join-Path $env:ProgramData 'Church Show Sync'
$program = Join-Path $env:ProgramFiles 'Church Show Sync\suite-sync.exe'
$password = 'only for this try ' + (Get-Random)
$logs = Join-Path ([IO.Path]::GetTempPath()) 'try-installer'
New-Item -ItemType Directory -Force $logs | Out-Null

function Say($words) { Write-Host "== $words" }
$failed = [Collections.Generic.List[string]]::new()
# Goes on after a failure, so one try finds as much as it can.
function Check($ok, $what) { if (-not $ok) { Write-Host "FAILED: $what"; $failed.Add($what) } }
function Msi($what, $file) {
    $log = $script:msiLog = Join-Path $logs "msi-$((Get-ChildItem $logs).Count).log"
    $p = Start-Process msiexec -ArgumentList $what, "`"$file`"", '/qn', '/norestart', '/l*v', "`"$log`"" -Wait -PassThru
    if ($p.ExitCode -ne 0) {
        Select-String -Path $log -Pattern 'error \d+|return value 3|Return value 3' -Context 12, 2 | Select-Object -First 6 | Out-Host
        throw "FAILED: msiexec $what ended with $($p.ExitCode)"
    }
}
function Get-Running {
    foreach ($i in 1..40) {
        try { return Invoke-RestMethod "$site/health" -TimeoutSec 3 } catch { Start-Sleep -Milliseconds 500 }
    }
    throw 'FAILED: the server does not answer'
}
function Post($path, $body, $token = 'none') {
    Invoke-RestMethod "$site$path" -Method Post -ContentType 'application/json' -Headers @{ Authorization = "Bearer $token" } -Body ($body | ConvertTo-Json)
}
function SignInLocally($address) {
    $body = @{ email = 'pat@example.org'; password = $password; app = 'suite-admin'; device = 'Other computer' } | ConvertTo-Json
    (Invoke-RestMethod "https://$address/v1/login" -Method Post -ContentType 'application/json' -Body $body -SkipCertificateCheck).token
}
function SignIn { (Post '/v1/login' @{ email = 'pat@example.org'; password = $password; app = 'suite-admin'; device = 'Try' }).token }
function Check-Closed {
    $acl = Get-Acl $data
    Check $acl.AreAccessRulesProtected 'the data folder takes rights from ProgramData'
    $who = $acl.Access | ForEach-Object { $_.IdentityReference.Translate([Security.Principal.SecurityIdentifier]).Value } | Sort-Object -Unique
    $service = ([Security.Principal.NTAccount]'NT SERVICE\ChurchShowSync').Translate([Security.Principal.SecurityIdentifier]).Value
    Check (-not (Compare-Object $who @('S-1-5-18', 'S-1-5-32-544', $service))) "the data folder is open to $who"
}
function Check-Library {
    $token = SignIn
    Invoke-WebRequest "$site/v1/blobs/$hash" -Headers @{ Authorization = "Bearer $token" } -OutFile "$logs\back"
    Check ((Get-FileHash "$logs\back" -Algorithm SHA256).Hash.ToLower() -eq $hash) 'the uploaded file came back different'
}

try {
    Check (-not (Get-Service ChurchShowSync -ErrorAction SilentlyContinue)) 'this computer has the server already'
    Check (-not (Test-Path $data)) 'this computer has a data folder already'

    Say 'A new server'
    Msi '/i' $Before
    $version = (Get-Running).version
    $s = Get-CimInstance Win32_Service -Filter "Name='ChurchShowSync'"
    Check ($s.State -eq 'Running' -and $s.StartMode -eq 'Auto' -and $s.StartName -eq 'NT SERVICE\ChurchShowSync') "the service is $($s | Out-String)"
    Check ((sc.exe qfailure ChurchShowSync | Out-String) -match '(?s)RESTART.*RESTART.*RESTART') 'the service does not start again after a crash'
    Check ((sc.exe qfailureflag ChurchShowSync | Out-String) -match 'TRUE') 'the service does not start again after an error'
    $time = (Get-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Services\ChurchShowSync).PreshutdownTimeout
    Check ($time -eq 20000) "the service gets another time when Windows shuts down: $time"
    Check-Closed
    $rules = Get-NetFirewallRule -DisplayName 'Church Show Sync, *'
    Check ($rules.Count -eq 2 -and -not ($rules | Where-Object { "$($_.Profile)" -notin 'Private', 'Domain' })) "the firewall rules are $($rules | Out-String)"
    foreach ($r in $rules) {
        Check (($r | Get-NetFirewallPortFilter).LocalPort -eq '47811' -and ($r | Get-NetFirewallApplicationFilter).Program -eq $program) 'a firewall rule is for something else'
    }
    $listens = (Get-NetTCPConnection -State Listen -LocalPort 8099).LocalAddress
    Check ("$listens" -eq '127.0.0.1') "the ordinary listener is on $listens"

    Say 'The first admin, a file, and a Local Connection'
    Check (Test-Path "$env:ProgramData\Microsoft\Windows\Start Menu\Programs\Church Show Sync.lnk") 'there is no Start menu shortcut'
    $code = ([regex]'(?:[0-9A-Z]{4}-){2}[0-9A-Z]{4}').Match((Get-Content "$data\setup-code.txt" -Raw)).Value
    Check $code 'there is no Setup Code'
    Post '/v1/setup' @{ name = 'Pat Lee'; email = 'pat@example.org'; password = $password; code = $code } | Out-Null
    Check (-not (Test-Path "$data\setup-code.txt")) 'the Setup Code is still there'
    $bytes = [byte[]]::new(900000); [Random]::new().NextBytes($bytes); [IO.File]::WriteAllBytes("$logs\picture", $bytes)
    $hash = (Get-FileHash "$logs\picture" -Algorithm SHA256).Hash.ToLower()
    Invoke-RestMethod "$site/v1/blobs/$hash" -Method Put -InFile "$logs\picture" -Headers @{ Authorization = "Bearer $(SignIn)" } | Out-Null
    Check-Library
    $mine = (Invoke-RestMethod "$site/v1/server" -Headers @{ Authorization = "Bearer $(SignIn)" })
    Check ($mine.local_addresses.Count -gt 0) 'the server names no local address'
    $hello = Invoke-RestMethod "https://$($mine.local_addresses[0])/v1/hello" -SkipCertificateCheck
    Check ($hello.version -eq $version) 'no Local Connection'
    Check (SignInLocally $mine.local_addresses[0]) 'nobody can sign in over a Local Connection'

    Say 'Another person on this computer'
    $other = "try$(Get-Random -Maximum 99999)"; $pw = ConvertTo-SecureString "Aa1!$([guid]::NewGuid())" -AsPlainText -Force
    New-LocalUser $other -Password $pw | Out-Null
    Add-LocalGroupMember -SID 'S-1-5-32-545' -Member $other -ErrorAction SilentlyContinue
    $as = [pscredential]::new("$env:COMPUTERNAME\$other", $pw)
    foreach ($path in $data, "$data\sync.sqlite", "$data\logs\server.log") {
        $p = Start-Process cmd.exe -Credential $as -WorkingDirectory 'C:\' -ArgumentList '/c', "dir `"$path`" && type `"$path`"" -Wait -PassThru -WindowStyle Hidden
        Check ($p.ExitCode -ne 0) "another person can open $path"
    }
    # The same way must work for what they may open, or the check above says nothing.
    $p = Start-Process cmd.exe -Credential $as -WorkingDirectory 'C:\' -ArgumentList '/c', "dir `"$program`"" -Wait -PassThru -WindowStyle Hidden
    Check ($p.ExitCode -eq 0) 'the other person could not run anything'
    Remove-LocalUser $other

    Say 'A Second Copy in a shared folder that needs a name and password'
    $share = Join-Path $env:SystemDrive 'try-share'; New-Item -ItemType Directory $share | Out-Null
    $keeper = "keep$(Get-Random -Maximum 99999)"; $keeperPassword = "Aa1!$([guid]::NewGuid())"
    New-LocalUser $keeper -Password (ConvertTo-SecureString $keeperPassword -AsPlainText -Force) | Out-Null
    icacls $share /inheritance:r /grant "${keeper}:(OI)(CI)F" '*S-1-5-32-544:(OI)(CI)F' | Out-Null
    New-SmbShare -Name try-share -Path $share -FullAccess $keeper | Out-Null
    $folder = "\\$env:COMPUTERNAME\try-share"
    $copyTo = @{ Uri = "$site/v1/admin/second-copy"; Method = 'Put'; ContentType = 'application/json'; Body = (@{ folder = $folder } | ConvertTo-Json); SkipHttpErrorCheck = $true }
    $r = Invoke-WebRequest @copyTo -Headers @{ Authorization = "Bearer $(SignIn)" }
    Check ($r.StatusCode -eq 400 -and $r.Content -like '*SYNC_BACKUP_COPY_USER*') "without the password: $($r.StatusCode) $($r.Content)"
    "SYNC_BACKUP_COPY_USER=$env:COMPUTERNAME\$keeper`nSYNC_BACKUP_COPY_PASSWORD=$keeperPassword`nSYNC_BACKUP_COPY_DIR=$folder" | Set-Content "$data\server.env" -Encoding utf8NoBOM
    Restart-Service ChurchShowSync; Get-Running | Out-Null
    $r = Invoke-WebRequest @copyTo -Headers @{ Authorization = "Bearer $(SignIn)" }
    Check ($r.StatusCode -eq 200) "with the password: $($r.StatusCode) $($r.Content)"
    Post '/v1/admin/backups' @{} (SignIn) | Out-Null
    foreach ($i in 1..40) { if (Get-ChildItem $share -Filter *.sqlite) { break }; Start-Sleep -Milliseconds 500 }
    Check (Get-ChildItem $share -Filter *.sqlite) 'no backup arrived in the shared folder'

    Say 'Updating, with rights that somebody changed'
    icacls "$data\sync.sqlite" /grant '*S-1-1-0:R' | Out-Null
    # An open Services window holds the service like this.
    $window = [ServiceProcess.ServiceController]::new('ChurchShowSync'); $held = $window.ServiceHandle
    Msi '/i' $Now
    Get-Running | Out-Null; Check-Closed; Check-Library
    $left = (Get-Acl "$data\sync.sqlite").Access | Where-Object { -not $_.IsInherited }
    Check (-not $left) "the database kept rights of its own: $($left | Out-String)"
    Check ((Get-NetFirewallRule -DisplayName 'Church Show Sync, *').Count -eq 2) 'the update lost a firewall rule'
    Check ([Environment]::GetEnvironmentVariable('PATH', 'Machine') -like '*Church Show Sync*') 'the update lost PATH'
    $apps = Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*' | Where-Object DisplayName -eq 'Church Show Sync'
    Check (@($apps).Count -eq 1) "Windows lists $(@($apps).Count) of them"

    Say 'Going back, and forward again'
    Msi '/i' $Before; Get-Running | Out-Null; Check-Library
    Check (Test-Path $program) 'going back left no program'
    Msi '/i' $Now; Get-Running | Out-Null; Check-Library
    $held.Close(); $window.Close()

    Say 'Repairing it'
    Stop-Service ChurchShowSync; Remove-Item $program
    Msi '/fa' $Now; Get-Running | Out-Null; Check-Library

    Say 'Starting again after a crash'
    Stop-Process -Name suite-sync -Force; Start-Sleep 7
    Get-Running | Out-Null

    Say 'Uninstalling, which leaves the data'
    Msi '/x' $Now
    Check (-not (Get-Service ChurchShowSync -ErrorAction SilentlyContinue)) 'the service is still there'
    Check (-not (Test-Path (Split-Path $program))) 'the program folder is still there'
    Check (-not (Get-NetFirewallRule -DisplayName 'Church Show Sync, *' -ErrorAction SilentlyContinue)) 'the firewall rules are still there'
    Check ([Environment]::GetEnvironmentVariable('PATH', 'Machine') -notlike '*Church Show Sync*') 'PATH still names the program'
    Check (Test-Path "$data\sync.sqlite") 'the data is gone'

    Say 'Installing it while something else has its port, and then again'
    $taken = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 8099); $taken.Start()
    Msi '/i' $Now
    $said = Get-Content "$data\logs\server.log" -Tail 1
    Check ($said -like '*using that port*') "the log says: $said"
    $taken.Stop()
    Start-Service ChurchShowSync; Get-Running | Out-Null; Check-Library
    Msi '/x' $Now

    Say 'A folder that somebody else made first'
    Rename-Item $data "$data (kept)"
    New-Item -ItemType Directory $data | Out-Null
    icacls $data /setowner '*S-1-5-32-545' | Out-Null
    Msi '/i' $Now
    Check ((Get-Service ChurchShowSync).Status -ne 'Running') 'the server uses a folder that belongs to somebody else'
    Check (-not (Test-Path "$data\sync.sqlite")) 'the server wrote into it'
    Msi '/x' $Now

    Say 'A link that somebody put there first'
    Remove-Item $data -Recurse -Force
    $theirs = Join-Path $env:SystemDrive 'try-theirs'; New-Item -ItemType Directory $theirs | Out-Null
    New-Item -ItemType Junction $data -Target $theirs | Out-Null
    $before = (Get-Acl $theirs).Sddl
    Msi '/i' $Now
    Check ((Get-Service ChurchShowSync).Status -ne 'Running') 'the server follows a link to somebody else''s folder'
    Check (-not (Get-ChildItem $theirs) -and (Get-Acl $theirs).Sddl -eq $before) 'the installer changed what the link leads to'
    Msi '/x' $Now
    if ($failed.Count) { throw "FAILED: $($failed.Count) checks" }
    Write-Host "== All passed, $version"
} catch {
    Write-Host $_
    Write-Host '-- the service'; Get-CimInstance Win32_Service -Filter "Name='ChurchShowSync'" | Format-List State, ExitCode, ServiceSpecificExitCode, StartName, PathName | Out-Host
    Write-Host '-- its log'; Get-Content "$data\logs\server.log" -Tail 25 -ErrorAction SilentlyContinue | Where-Object { $_ -notlike '*Setup Code*' } | Out-Host
    Write-Host '-- Windows Installer'; Select-String -Path $msiLog -Pattern 'AfterInstall|OpenIt|1722|ExecServiceControl|ServiceControl|RemoveExistingProducts|return value [^1]' -ErrorAction SilentlyContinue | Select-Object -Last 40 | ForEach-Object { $_.Line } | Out-Host
    Write-Host "-- Windows's event log"; try { Get-WinEvent -FilterHashtable @{ LogName = 'Application'; ProviderName = 'Church Show Sync' } -MaxEvents 5 | Format-List TimeCreated, Message | Out-Host } catch { Write-Host 'nothing' }
    exit 1
}
