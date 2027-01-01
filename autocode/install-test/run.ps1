# autocode/install-test/run.ps1: the cells of AutoCode's Windows installer (docs/decisions/autocode.md#installing-it).
#
# Each runs install-autocode.ps1 against a fake release made here (a file:// -BaseUrl), with LOCALAPPDATA
# and APPDATA in a fresh folder, and checks what it did on disk. The fake program is a small Go one that
# answers --version with its stamp.
#
#   powershell -ExecutionPolicy Bypass -File autocode/install-test/run.ps1   (from the repo's root; needs go)
#
# It prints a PASS or FAIL line per cell; its exit status is the number of failures.

$ErrorActionPreference = "Stop"
$script = Join-Path (Split-Path -Parent $PSScriptRoot) "install-autocode.ps1"
$work = Join-Path ([IO.Path]::GetTempPath()) ("autocode-installer-test-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $work | Out-Null
$global:pass = 0
$global:fail = 0
function Cell([string]$Name, [bool]$Ok, [string]$Why) {
	if ($Ok) { $global:pass++; Write-Host "PASS  $Name" } else { $global:fail++; Write-Host "FAIL  ${Name}: $Why" }
}

$R = Join-Path $work "release"
$src = Join-Path $work "fake"
New-Item -ItemType Directory -Force -Path $R, $src | Out-Null
Set-Content -LiteralPath (Join-Path $src "go.mod") -Value "module fake`n`ngo 1.21`n"
Set-Content -LiteralPath (Join-Path $src "main.go") -Value @'
package main

import (
	"fmt"
	"os"
	"time"
)

var says = "nothing"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--wait" {
		time.Sleep(time.Minute)
	}
	fmt.Println(says)
}
'@

# Fake makes a program at Exe that says Says.
function Fake([string]$Exe, [string]$Says) {
	New-Item -ItemType Directory -Force -Path (Split-Path -Parent $Exe) | Out-Null
	Push-Location $src
	try { & go build -ldflags "-X 'main.says=$Says'" -o $Exe . ; if ($LASTEXITCODE -ne 0) { throw "go build failed" } } finally { Pop-Location }
}

# Publish adds that AutoCode release, its program saying Says (the version when not given).
function Publish([string]$V, [string]$Says = $V) {
	$d = Join-Path $R "download\autocode\$V"
	New-Item -ItemType Directory -Force -Path $d | Out-Null
	$n = "autocode-$V-windows-amd64"
	$exe = Join-Path $work "build\$V\$n.exe"
	Fake $exe "autocode $Says"
	Compress-Archive -LiteralPath $exe -DestinationPath (Join-Path $d "$n.zip") -Force
	Set-Content -LiteralPath (Join-Path $d "$n.zip.sha256") -Value ("{0}  {1}" -f (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $d "$n.zip")).Hash.ToLower(), "$n.zip")
}

# Releases writes a page of the list of releases as GitHub's API does, in that order. TAG+pre is marked a
# prerelease, and TAG+draft a draft.
function Releases([string[]]$Tags, [string]$File = "releases.json") {
	$all = @($Tags | ForEach-Object {
			$pre = ([string]$_.EndsWith("+pre")).ToLower()
			$draft = ([string]$_.EndsWith("+draft")).ToLower()
			'{"tag_name": "' + ($_ -split "\+")[0] + '", "draft": ' + $draft + ', "prerelease": ' + $pre + ', "body": "the \"tag_name\": \"autocode/v9.9.9\" of a note"}'
		})
	[IO.File]::WriteAllText((Join-Path $R $File), "[" + ($all -join ",`n") + "]")
}

$base = ([Uri](Resolve-Path $work).Path).AbsoluteUri + "/release"
$ps = (Get-Process -Id $PID).Path

# Home starts a cell: a fresh folder, and Inst runs the installer in it: its exit code, and $global:out.
function Home([string]$Name) {
	$global:H = Join-Path $work $Name
	$env:LOCALAPPDATA = Join-Path $H "Local"
	$env:APPDATA = Join-Path $H "Roaming"
	New-Item -ItemType Directory -Force -Path $env:LOCALAPPDATA, $env:APPDATA | Out-Null
	$global:bin = Join-Path $env:LOCALAPPDATA "Programs\AutoCode\autocode.exe"
	$global:lnk = Join-Path $env:APPDATA "Microsoft\Windows\Start Menu\Programs\AutoCode.lnk"
	$env:AUTOCODE_AUTODOC = $current
}
function Inst([string[]]$More = @()) {
	$ErrorActionPreference = "Continue" # its stderr is part of what a cell reads
	& $ps -NoProfile -ExecutionPolicy Bypass -File $script -Yes -BaseUrl $base @More *> (Join-Path $work "out.txt")
	$code = $LASTEXITCODE
	$global:out = [string](Get-Content -Raw -LiteralPath (Join-Path $work "out.txt"))
	return $code
}
# Answered is Inst without -Yes, with Answer to what it asks; no launcher, so that it asks one thing.
function Answered([string]$Answer, [string[]]$Shell = @()) {
	$ErrorActionPreference = "Continue"
	$Answer | & $ps -NoProfile @Shell -ExecutionPolicy Bypass -File $script -NoLauncher -BaseUrl $base *> (Join-Path $work "out.txt")
	$code = $LASTEXITCODE
	$global:out = [string](Get-Content -Raw -LiteralPath (Join-Path $work "out.txt"))
	return $code
}
function Says([string]$Exe = $bin) { if (Test-Path -LiteralPath $Exe) { return [string](& $Exe) } else { return "" } }

$kept = $env:LOCALAPPDATA, $env:APPDATA, $env:AUTOCODE_AUTODOC
try {
	Publish "v0.1.0"
	Publish "v0.2.0"
	Publish "v0.10.0"
	Publish "v0.12.0" "v0.1.0"
	Releases "v0.3.20", "autocode/v0.1.0", "v0.3.19"
	$current = Join-Path $work "autodoc-current\autodoc.exe"
	Fake $current "autodoc v9.0.0"
	$wsh = New-Object -ComObject WScript.Shell

	Home "fresh"
	$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
	$code = Inst
	Cell "a fresh install" ($code -eq 0 -and (Says) -eq "autocode v0.1.0") "exit ${code}: $out"
	$s = $wsh.CreateShortcut($lnk)
	Cell "its Start menu shortcut, minimized" ((Test-Path -LiteralPath $lnk) -and $s.TargetPath -eq $bin -and $s.WindowStyle -eq 7) "it runs $($s.TargetPath), style $($s.WindowStyle)"
	Cell "the PATH unchanged, and how to change it printed" ([Environment]::GetEnvironmentVariable("Path", "User") -eq $userPath -and $out -match "isn't on your PATH") $out
	Cell "a current AutoDoc needs no word" ($out -notmatch "AutoCode needs|isn't installed") $out
	Cell "nothing in AutoDoc's folders" (-not (Test-Path (Join-Path $env:LOCALAPPDATA "autodoc")) -and -not (Test-Path (Join-Path $env:LOCALAPPDATA "Programs\AutoDoc"))) "there is"
	$code = Inst
	Cell "a rerun says that it is installed" ($code -eq 0 -and $out -match "installed already") "exit ${code}: $out"

	# a running one is replaced, by the highest version whatever the list's order
	Releases "autocode/v0.11.0-rc.1", "autocode/v0.12.0+pre", "autocode/v0.15.0+draft", "v0.3.20", "autocode/v0.2.0", "autocode/v0.10.0", "autocode/v0.1.0"
	$running = Start-Process -FilePath $bin -ArgumentList "--wait" -PassThru -WindowStyle Hidden
	$code = Inst
	Cell "an update under a running one, to the highest version" ($code -eq 0 -and (Says) -eq "autocode v0.10.0" -and -not $running.HasExited) "exit ${code}, it says $(Says), the running one has ended: $($running.HasExited): $out"
	if (-not $running.HasExited) { $running.Kill(); $running.WaitForExit() }
	$code = Inst @("-Version", "autocode/v0.2.0")
	$left = @(Get-ChildItem -LiteralPath (Split-Path -Parent $bin) -Force | Where-Object { $_.Name -ne "autocode.exe" })
	Cell "a version that is named; what was moved aside is gone" ($code -eq 0 -and (Says) -eq "autocode v0.2.0" -and $left.Count -eq 0) "exit ${code}, it says $(Says), left: $($left.Name -join ', '): $out"

	Releases (@("autocode/v0.1.0") + @(0..98 | ForEach-Object { "v0.0.$_" }))
	Releases @("v0.0.100", "autocode/v0.2.0") "releases-2.json"
	$code = Inst
	Cell "the highest version is looked for on every page" ($code -eq 0 -and (Says) -eq "autocode v0.2.0" -and $out -match "installed already") "exit ${code}, it says $(Says): $out"
	Remove-Item -LiteralPath (Join-Path $R "releases-2.json")

	# an install cut off between its two renames: the next one brings the old program back before it needs
	# the network; and a second rename that fails gives it its name back at once
	$dir = Split-Path -Parent $bin
	Move-Item -LiteralPath $bin -Destination (Join-Path $dir ".autocode.old.4711.exe")
	Rename-Item -LiteralPath (Join-Path $R "releases.json") "away.json"
	$code = Inst
	Rename-Item -LiteralPath (Join-Path $R "away.json") "releases.json"
	Cell "after an interrupted install, the old one is brought back with no network" ($code -eq 4 -and (Says) -eq "autocode v0.2.0") "exit ${code}, it says $(Says): $out"
	# another install, between its two renames: this one waits, and takes none of its files
	$lock = [IO.File]::Open((Join-Path $dir ".autocode.lock"), "OpenOrCreate", "ReadWrite", "None")
	$its = (Join-Path $dir ".autocode.old.4712.exe"), (Join-Path $dir ".autocode.new.4712.exe")
	Move-Item -LiteralPath $bin -Destination $its[0]
	Copy-Item -LiteralPath (Join-Path $work "build\v0.10.0\autocode-v0.10.0-windows-amd64.exe") -Destination $its[1]
	$p = Start-Process -FilePath $ps -PassThru -WindowStyle Hidden -RedirectStandardOutput (Join-Path $work "second.txt") -ArgumentList "-NoProfile -ExecutionPolicy Bypass -File `"$script`" -Yes -BaseUrl $base -Version v0.2.0"
	Start-Sleep -Seconds 8
	$waits = -not $p.HasExited -and -not (Test-Path -LiteralPath $bin) -and (Test-Path -LiteralPath $its[0]) -and (Test-Path -LiteralPath $its[1]) -and ((Get-Content -Raw (Join-Path $work "second.txt")) -match "Waiting for another install")
	Move-Item -LiteralPath $its[1] -Destination $bin
	$between = Says
	$lock.Close()
	$ended = $p.WaitForExit(120000)
	Cell "two installs at once: the second waits for the first" ($waits -and $between -eq "autocode v0.10.0" -and $ended -and (Says) -eq "autocode v0.2.0" -and -not (Test-Path -LiteralPath $its[0]) -and -not (Test-Path -LiteralPath (Join-Path $dir ".autocode.lock"))) "waited: $waits, ended: $ended, it says $(Says): $(Get-Content -Raw (Join-Path $work 'second.txt'))"

	# a file made in the folder from now on can't be renamed, and the old program can
	New-Item -ItemType File -Path (Join-Path $dir ".autocode.lock") | Out-Null
	foreach ($f in $bin, (Join-Path $dir ".autocode.lock")) { & icacls $f /inheritance:d /Q | Out-Null }
	& icacls $dir /deny "*S-1-1-0:(OI)(IO)(DE)" /Q | Out-Null
	& icacls $dir /deny "*S-1-1-0:(DC)" /Q | Out-Null
	$code = Inst @("-Version", "v0.10.0")
	& icacls $dir /remove:d "*S-1-1-0" /Q | Out-Null
	Cell "a second rename that fails: exit 4, and the old one has its name back" ($code -eq 4 -and (Says) -eq "autocode v0.2.0" -and $out -match "couldn't install") "exit ${code}, it says $(Says): $out"
	& icacls $dir /reset /T /Q | Out-Null

	# what is refused leaves the old install as it was
	$sum = Join-Path $R "download\autocode\v0.1.0\autocode-v0.1.0-windows-amd64.zip.sha256"
	$good = Get-Content -Raw -LiteralPath $sum
	foreach ($c in @(
			@("a checksum that doesn't match", ("0" * 64 + "  x"), @("-Version", "v0.1.0"), "match its checksum"),
			@("an empty checksum", "", @("-Version", "v0.1.0"), "match its checksum"),
			@("a release that isn't there", $good, @("-Version", "v0.5.0"), "didn't download"),
			@("a program that says another version", $good, @("-Version", "v0.12.0"), 'says "v0.1.0"'))) {
		[IO.File]::WriteAllText($sum, $c[1])
		$code = Inst $c[2]
		Cell "$($c[0]): exit 4, the old one untouched" ($code -eq 4 -and (Says) -eq "autocode v0.2.0" -and $out -match $c[3]) "exit ${code}, it says $(Says): $out"
	}
	[IO.File]::WriteAllText($sum, $good)
	Releases "v0.3.20", "v0.3.19"
	$code = Inst
	Cell "no AutoCode released yet: exit 4, and it says so" ($code -eq 4 -and $out -match "no AutoCode release") "exit ${code}: $out"
	Remove-Item -LiteralPath (Join-Path $R "releases.json")
	$code = Inst
	Cell "the list out of reach: exit 4" ($code -eq 4 -and $out -match "couldn't read the list") "exit ${code}: $out"
	Releases "autocode/v0.1.0"

	# AutoDoc missing, too old, and as needed
	Home "autodoc"
	Remove-Item Env:AUTOCODE_AUTODOC # and none is on the PATH of who runs this
	$code = Inst
	Cell "AutoDoc missing: AutoCode installed, and the line that installs AutoDoc" ($code -eq 0 -and (Says) -eq "autocode v0.1.0" -and $out -match "AutoDoc isn't installed" -and $out -match "install-autodoc\.ps1 \| iex") "exit ${code}: $out"
	$installed = Join-Path $env:LOCALAPPDATA "Programs\AutoDoc\autodoc.exe"
	# and without -Yes it offers to install AutoDoc, by AutoDoc's own installer: here one that puts a fake
	# AutoDoc there, or fails
	New-Item -ItemType Directory -Force -Path (Join-Path $R "latest\download") | Out-Null
	$theirs = Join-Path $R "latest\download\install-autodoc.ps1"
	$fake = Join-Path $work "theirs\autodoc.exe"
	Fake $fake "autodoc v9.0.0"
	Set-Content -LiteralPath $theirs -Value @(
		'$to = Join-Path $env:LOCALAPPDATA "Programs\AutoDoc"'
		'New-Item -ItemType Directory -Force -Path $to | Out-Null'
		"Copy-Item -LiteralPath '$fake' -Destination `$to"
		'Write-Host "the installer of AutoDoc ran"')
	$code = Answered "y"
	Cell "AutoDoc missing, and yes: AutoDoc's installer runs" ($code -eq 0 -and $out -match "the installer of AutoDoc ran" -and $out -match "Done\." -and $out -notmatch "install-autodoc\.ps1 \| iex" -and (Says $installed) -eq "autodoc v9.0.0") "exit ${code}: $out"
	Remove-Item -LiteralPath $installed -ErrorAction SilentlyContinue
	$code = Answered "n"
	Cell "AutoDoc missing, and no: the line that installs it" ($code -eq 0 -and $out -match "install-autodoc\.ps1 \| iex" -and -not (Test-Path -LiteralPath $installed)) "exit ${code}: $out"
	Set-Content -LiteralPath $theirs -Value "exit 4"
	$code = Answered "y"
	Cell "AutoDoc's installer fails: it says so, and the line" ($code -eq 0 -and $out -match "ended with an error" -and $out -match "won't start before" -and $out -match "install-autodoc\.ps1 \| iex") "exit ${code}: $out"
	Remove-Item -LiteralPath $theirs
	$code = Answered "y"
	Cell "AutoDoc's installer out of reach: it says so, and the line" ($code -eq 0 -and $out -match "didn't download" -and $out -match "won't start before" -and $out -match "install-autodoc\.ps1 \| iex") "exit ${code}: $out"
	$code = Answered "y" @("-NonInteractive")
	Cell "AutoDoc missing, in a PowerShell that can't ask: the line, and on to the end" ($code -eq 0 -and $out -match "install-autodoc\.ps1 \| iex" -and $out -match "Done\." -and $out -notmatch "didn't download") "exit ${code}: $out"
	Fake $installed "autodoc v9.0.0"
	$env:AUTOCODE_AUTODOC = "no-such-autodoc"
	$code = Inst
	Cell "one that is named and isn't there is said, though another is installed" ($code -eq 0 -and $out -match "names an AutoDoc that can't be run, no-such-autodoc") "exit ${code}: $out"
	$least = [regex]::Match((Get-Content -Raw -LiteralPath $script), 'AutodocLeast = "(v[\d.]+)"').Groups[1].Value
	foreach ($c in @(@("v0.3.9", $true), @($least, $false), @("v0.10.0", $false))) {
		$env:AUTOCODE_AUTODOC = Join-Path $H "autodoc-$($c[0])\autodoc.exe"
		Fake $env:AUTOCODE_AUTODOC "autodoc $($c[0])"
		$code = Inst
		Cell "AutoDoc $($c[0]), with $least needed" ($code -eq 0 -and ($out -match "needs AutoDoc") -eq $c[1]) "exit ${code}: $out"
	}

	# one that only its install record names, off the PATH
	Home "nothing"
	$code = Inst @("-Version", "v0.5.0")
	Cell "a first install that fails leaves no folder" ($code -eq 4 -and -not (Test-Path -LiteralPath (Split-Path -Parent $bin))) "exit ${code}: $out"
	Home "record"
	Remove-Item Env:AUTOCODE_AUTODOC
	$own = Join-Path $H "else\autodoc.exe"
	Fake $own "autodoc v0.1.0"
	New-Item -ItemType Directory -Force -Path (Join-Path $env:LOCALAPPDATA "autodoc") | Out-Null
	[IO.File]::WriteAllText((Join-Path $env:LOCALAPPDATA "autodoc\install.toml"), "method = `"script`"`nbin          = `"$($own.Replace('\', '\\'))`"`n")
	$code = Inst
	Cell "the AutoDoc of its install record is found" ($code -eq 0 -and $out.Contains("$own is v0.1.0")) "exit ${code}: $out"

	# the shortcut of another is kept; a folder with a space and letters beyond ASCII; and no shortcut
	Home "launcher"
	New-Item -ItemType Directory -Force -Path (Split-Path -Parent $lnk) | Out-Null
	$other = Join-Path $env:SystemRoot "System32\notepad.exe"
	$s = $wsh.CreateShortcut($lnk); $s.TargetPath = $other; $s.Save()
	$code = Inst
	Cell "a shortcut that runs another program is kept" ($code -eq 0 -and $wsh.CreateShortcut($lnk).TargetPath -eq $other) "exit ${code}: $out"
	Home "prefix"
	$own = Join-Path $H ("Auto Code-" + [char]0x00E9)
	$code = Inst @("-NoLauncher", "-Prefix", $own)
	Cell "-NoLauncher adds none, and -Prefix is where it goes" ($code -eq 0 -and (Says (Join-Path $own "autocode.exe")) -eq "autocode v0.1.0" -and -not (Test-Path -LiteralPath $lnk) -and -not (Test-Path -LiteralPath $bin)) "exit ${code}: $out"

	# piped into iex, a failure doesn't end the shell it is typed in
	Home "iex"
	$env:AUTOCODE_RELEASES = "$base/nowhere"
	$ErrorActionPreference = "Continue"
	$said = & $ps -NoProfile -ExecutionPolicy Bypass -Command "Get-Content -Raw -LiteralPath '$script' | Invoke-Expression; 'still here'" 2>&1 | Out-String
	$ErrorActionPreference = "Stop"
	Remove-Item Env:AUTOCODE_RELEASES
	Cell "in iex a failure is said, and the shell goes on" ($said -match "couldn't read the list" -and $said -match "still here") $said
} finally {
	$env:LOCALAPPDATA, $env:APPDATA, $env:AUTOCODE_AUTODOC = $kept
	Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
}
Write-Host "AutoCode installer cells: PASS=$global:pass FAIL=$global:fail"
exit $global:fail
