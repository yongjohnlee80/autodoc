# install-autocode.ps1: installs AutoCode for this user on Windows, with no administrator rights
# (docs/decisions/autocode.md#installing-it).
#
#   irm https://raw.githubusercontent.com/yongjohnlee80/autodoc/main/autocode/install-autocode.ps1 | iex
#   powershell -ExecutionPolicy Bypass -File install-autocode.ps1 [-Version vX.Y.Z] [-Yes] [-NoLauncher] [-AddToPath] [-Prefix DIR] [-BaseUrl URL]
#
# What install-autocode.sh does, on Windows: the newest autocode/v* release (GitHub's "latest" is always
# AutoDoc's), checked against its sha256, as PREFIX\autocode.exe (PREFIX defaults to
# %LOCALAPPDATA%\Programs\AutoCode), with a Start menu shortcut. Run again, it updates. When
# AutoDoc is missing it offers to run AutoDoc's own installer, and when it is too old it says what to
# run. The build is unsigned: Windows may say the
# publisher is unknown the first time it runs.
#
# Exit codes, as install-autocode.sh's: 0 installed or current; 2 no build for this system; 4 a download, a
# checksum or the install failed (what was installed before is untouched). Piped into iex it has none, and
# the terminal stays open. It changes the user's PATH only with -AddToPath; otherwise it prints how.

[CmdletBinding()]
param(
	[string]$Version = "",
	[switch]$Yes,
	[switch]$NoLauncher,
	[switch]$AddToPath,
	[string]$Prefix = "",
	[string]$BaseUrl = ""
)

$AutodocLeast = "v0.3.20" # as install-autocode.sh's; install-test/run.sh holds them together

& {
	$ErrorActionPreference = "Stop"
	$ProgressPreference = "SilentlyContinue" # Invoke-WebRequest's progress bar slows a download many times over
	[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

	$repo = "yongjohnlee80/autodoc"
	$releases = "https://github.com/$repo/releases"
	$base = $BaseUrl
	if ($base -eq "") { $base = if ($env:AUTOCODE_RELEASES) { $env:AUTOCODE_RELEASES } else { $releases } }
	$base = $base.TrimEnd("/")
	$dir = $Prefix
	if ($dir -eq "") { $dir = Join-Path $env:LOCALAPPDATA "Programs\AutoCode" }
	$dir = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($dir) # the shortcut names it from anywhere
	$bin = Join-Path $dir "autocode.exe"
	$tmp = Join-Path ([IO.Path]::GetTempPath()) ("autocode-install-" + [Guid]::NewGuid().ToString("N"))

	function Say([string]$m) { Write-Host $m }
	# Stop-Install ends the install with exit code Code and why.
	function Stop-Install([int]$Code, [string]$Why) { $script:AutocodeExit = $Code; throw $Why }

	# Fetch downloads Url into File; a file:// URL works too, as the tests use.
	function Fetch([string]$Url, [string]$File) {
		if ($Url.StartsWith("file://")) { Copy-Item -LiteralPath ([Uri]$Url).LocalPath -Destination $File -Force; return }
		Invoke-WebRequest -UseBasicParsing -Uri $Url -OutFile $File
	}

	# Newest is AutoCode's newest version, the highest in the whole list of releases, "" for none. A draft,
	# one marked a prerelease, and one whose version has a suffix (v1.0.0-rc.1) are for who names them. The
	# list comes a hundred at a time: from GitHub, or from a base URL that isn't GitHub's (a mirror, or the
	# tests' fake release) as releases.json, releases-2.json and so on.
	function Newest {
		$file = Join-Path $tmp "releases.json"
		$found = @()
		for ($page = 1; ; $page++) {
			$url = if ($base.StartsWith("https://github.com/")) { "https://api.github.com/repos/" + $base.Substring("https://github.com/".Length) + "?per_page=100&page=$page" }
			elseif ($page -eq 1) { "$base/releases.json" } else { "$base/releases-$page.json" }
			Fetch $url $file
			$list = @(Get-Content -Raw -LiteralPath $file -Encoding UTF8 | ConvertFrom-Json | ForEach-Object { $_ })
			foreach ($r in $list) {
				if (-not $r.draft -and $r.prerelease -eq $false -and $r.tag_name -match "^autocode/v(\d+\.\d+\.\d+)$") { $found += [Version]$Matches[1] }
			}
			if ($list.Count -lt 100) { break }
		}
		if ($found.Count -eq 0) { return "" }
		return "v" + ($found | Sort-Object | Select-Object -Last 1)
	}

	# Version-Of is the vX.Y.Z that the program's --version names, "" when it names none.
	function Version-Of([string]$Exe) {
		if ($Exe -eq "" -or -not (Test-Path -LiteralPath $Exe)) { return "" }
		$ErrorActionPreference = "Continue" # its stderr is no error of this script's (Windows PowerShell 5.1)
		try { $out = & $Exe --version 2>$null | Out-String } catch { return "" }
		if ($out -match "v\d+\.\d+\.\d+[^\s]*") { return $Matches[0] }
		return ""
	}
	function Numbers([string]$V) { return [Version](($V -replace "^v", "") -replace "-.*$", "") }

	# Ask is whether the user answers yes. With -Yes, or nobody who can answer, it is no.
	function Ask([string]$Question) {
		if ($Yes -or -not [Environment]::UserInteractive) { return $false }
		try { return (Read-Host "$Question [y/N]") -match "^(y|yes)$" } catch { return $false } # PowerShell was started with -NonInteractive
	}

	# Shortcut adds a Start menu shortcut. One that runs this program is kept as it is; one that runs
	# another is replaced only when the user says so (-Yes asks nothing, and keeps it).
	function Shortcut {
		$menu = Join-Path $env:APPDATA "Microsoft\Windows\Start Menu\Programs"
		$lnk = Join-Path $menu "AutoCode.lnk"
		$shell = New-Object -ComObject WScript.Shell
		if (Test-Path -LiteralPath $lnk) {
			$old = $shell.CreateShortcut($lnk).TargetPath
			if ($old -eq $bin) { return }
			if (-not (Ask "The Start menu shortcut runs $old. Point it at $bin?")) { Say "Kept the Start menu shortcut, which runs $old."; return }
		}
		New-Item -ItemType Directory -Force -Path $menu | Out-Null
		$s = $shell.CreateShortcut($lnk)
		$s.TargetPath = $bin
		$s.WindowStyle = 7 # minimized: AutoCode gives up the console this opens, and nothing flashes
		$s.WorkingDirectory = $env:USERPROFILE
		$s.Description = "AutoCode"
		$s.Save()
		Say "Added the Start menu shortcut AutoCode."
	}

	# Install-Autodoc runs AutoDoc's own installer, its newest release's, from where this one's releases are,
	# in a PowerShell of its own, and answers whether AutoDoc is there after it.
	function Install-Autodoc {
		$file = Join-Path $tmp "install-autodoc.ps1"
		try { Fetch "$base/latest/download/install-autodoc.ps1" $file } catch { Say "AutoDoc's installer didn't download: $_"; return $false }
		Say ""
		$ErrorActionPreference = "Continue" # what it says on stderr is no error of this script's (Windows PowerShell 5.1)
		$shell = if ($PSVersionTable.PSEdition -eq "Core") { (Get-Process -Id $PID).Path } else { "powershell.exe" } # the ISE is none
		& $shell -NoProfile -ExecutionPolicy Bypass -File $file -BaseUrl $base | Out-Host
		if ($LASTEXITCODE -ne 0) { Say "AutoDoc's installer ended with an error." }
		return (Test-Path -LiteralPath (Join-Path $env:LOCALAPPDATA "Programs\AutoDoc\autodoc.exe"))
	}

	# Check-Autodoc looks for the AutoDoc that AutoCode would run on, where autocode does: on the PATH, in
	# AutoDoc's install record, and where its installer puts it. It offers to install one that is missing
	# (-Yes asks nothing, and installs none). Of one that is too old it says what to do and changes nothing:
	# it is the user's, installed in a way of theirs.
	function Check-Autodoc {
		$get = "  irm $releases/latest/download/install-autodoc.ps1 | iex"
		$name = if ($env:AUTOCODE_AUTODOC) { $env:AUTOCODE_AUTODOC } else { "autodoc" }
		$found = Get-Command $name -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
		if ($env:AUTOCODE_AUTODOC -and -not $found) { # autocode looks nowhere else then
			Say ""
			Say "`$env:AUTOCODE_AUTODOC names an AutoDoc that can't be run, ${name}: correct it, or remove it. AutoCode won't start before."
			return
		}
		$places = @(if ($found) { $found.Source })
		$record = Join-Path $env:LOCALAPPDATA "autodoc\install.toml"
		if (Test-Path -LiteralPath $record) {
			Get-Content -LiteralPath $record -Encoding UTF8 | ForEach-Object { if ($_ -match '^bin\s*=\s*"(.*)"\s*$') { $places += $Matches[1].Replace("\\", "\") } }
		}
		$usual = Join-Path $env:LOCALAPPDATA "Programs\AutoDoc\autodoc.exe"
		$places += $usual
		$autodoc = $places | Where-Object { $_ -ne "" -and (Test-Path -LiteralPath $_) } | Select-Object -First 1
		if (-not $autodoc) {
			Say ""
			Say "AutoCode runs on AutoDoc, and AutoDoc isn't installed."
			if (Ask "Install AutoDoc now, with its own installer?") {
				if (Install-Autodoc) { $autodoc = $usual } else {
					Say ""
					Say "AutoDoc isn't installed yet, and AutoCode won't start before."
				}
			}
		}
		if (-not $autodoc) {
			Say "Install it ($AutodocLeast or newer) with:"
			Say $get
			return
		}
		$has = Version-Of $autodoc
		if ($has -ne "" -and (Numbers $has) -lt (Numbers $AutodocLeast)) {
			Say ""
			Say "AutoCode needs AutoDoc $AutodocLeast or newer, and $autodoc is $has. Update it as you installed it; with its installer:"
			Say $get
		}
	}

	$script:AutocodeExit = 0
	$lock = $null
	$made = $false
	try {
		$arch = $env:PROCESSOR_ARCHITECTURE
		if ($arch -ne "AMD64") { Stop-Install 2 "AutoCode has no Windows build for $arch yet: amd64 is the first." }
		# One install at a time in this folder: another's files are left alone while it runs. The lock is a
		# file held open, so it goes with the process that has it, however that ends.
		try {
			$made = -not (Test-Path -LiteralPath $dir)
			New-Item -ItemType Directory -Force -Path $dir | Out-Null
		} catch { Stop-Install 4 "couldn't make ${dir}: $_" }
		for ($waited = 0; -not $lock; $waited++) {
			try { $lock = New-Object IO.FileStream((Join-Path $dir ".autocode.lock"), [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None, 1, [IO.FileOptions]::DeleteOnClose) } catch {
				if ($waited -eq 0) { Say "Waiting for another install in $dir to end..." }
				# refused for good, and not for the moment in which the other's file is being deleted
				if ($waited -ge 10 -and $_.Exception.GetBaseException() -is [UnauthorizedAccessException]) { Stop-Install 4 "can't write in ${dir}: $_" }
				if ($waited -ge 600) { Stop-Install 4 "another install in $dir doesn't end" }
				Start-Sleep -Milliseconds 500
			}
		}
		# An install that was cut off between its two renames left no autocode.exe, and the old one whole
		# beside its place: that one gets its name back, before anything else can fail.
		if (-not (Test-Path -LiteralPath $bin)) {
			$whole = Get-ChildItem -LiteralPath $dir -Filter ".autocode.old.*.exe" -Force | Sort-Object LastWriteTime | Select-Object -Last 1
			if ($whole) { Move-Item -LiteralPath $whole.FullName -Destination $bin; Say "Brought back $bin, which an interrupted install had moved aside." }
		}
		New-Item -ItemType Directory -Force -Path $tmp | Out-Null
		$want = $Version -replace "^autocode/", ""
		if ($want -eq "") {
			try { $want = Newest } catch { Stop-Install 4 "couldn't read the list of releases at ${base}: try again later, or name one with -Version" }
			if ($want -eq "") { Stop-Install 4 "there is no AutoCode release at $base yet" }
		}
		if (-not $want.StartsWith("v")) { $want = "v$want" }

		$installed = Version-Of $bin
		if ($installed -eq $want) {
			Say "AutoCode $want is installed already ($bin)."
		} else {
			$name = "autocode-$want-windows-amd64"
			$zip = Join-Path $tmp "$name.zip"
			try {
				Fetch "$base/download/autocode/$want/$name.zip" $zip
				Fetch "$base/download/autocode/$want/$name.zip.sha256" "$zip.sha256"
			} catch { Stop-Install 4 "$name.zip didn't download: nothing was installed" }
			$sum = (([string](Get-Content -Raw -LiteralPath "$zip.sha256")) -split "\s+")[0]
			if ($sum -eq "" -or $sum -ne (Get-FileHash -Algorithm SHA256 -LiteralPath $zip).Hash) { Stop-Install 4 "$name.zip doesn't match its checksum: nothing was installed" }
			try { Expand-Archive -LiteralPath $zip -DestinationPath (Join-Path $tmp "unpack") -Force } catch { Stop-Install 4 "couldn't unpack $name.zip: nothing was installed" }
			$new = Join-Path $tmp "unpack\$name.exe"
			if (-not (Test-Path -LiteralPath $new)) { Stop-Install 4 "$name.zip holds no $name.exe: nothing was installed" }
			$got = Version-Of $new
			if ($got -ne $want) { Stop-Install 4 "the downloaded AutoCode says `"$got`", not ${want}: nothing was installed" }

			# A program that runs can't be replaced, but it can be renamed: the old one moves aside, and the
			# new one takes its name. When that fails, the old one gets its name back; when the install is cut
			# off between the two, the next one does that first.
			$staged = Join-Path $dir ".autocode.new.$PID.exe"
			$aside = Join-Path $dir ".autocode.old.$PID.exe"
			try {
				Copy-Item -LiteralPath $new -Destination $staged -Force
				if (Test-Path -LiteralPath $bin) { Move-Item -LiteralPath $bin -Destination $aside -Force }
				Move-Item -LiteralPath $staged -Destination $bin -Force
			} catch {
				$why = "$_"
				if (-not (Test-Path -LiteralPath $bin) -and (Test-Path -LiteralPath $aside)) { Move-Item -LiteralPath $aside -Destination $bin -Force }
				Remove-Item -LiteralPath $staged -Force -ErrorAction SilentlyContinue
				Stop-Install 4 "couldn't install ${bin}: $why"
			}
			# what earlier installs left: one that still runs can't be deleted, and the next install does it
			Get-ChildItem -LiteralPath $dir -Force | Where-Object { $_.Name -match "^\.autocode\.(old|new)\..*\.exe$" } | Remove-Item -Force -ErrorAction SilentlyContinue
			Say "Installed AutoCode $want as $bin."
			if ($installed -ne "") { Say "An AutoCode that runs is still ${installed}: start it again to use $want." }
		}

		if (-not $NoLauncher) { Shortcut }
		$userPath = [string][Environment]::GetEnvironmentVariable("Path", "User")
		if (-not (($userPath -split ";") -contains $dir)) {
			if ($AddToPath) {
				[Environment]::SetEnvironmentVariable("Path", (($userPath.TrimEnd(";"), $dir) -join ";").TrimStart(";"), "User")
				Say "Added $dir to your PATH: a new terminal finds autocode."
			} else {
				Say ""
				Say "$dir isn't on your PATH. To run autocode from a terminal, run this once (or install again with -AddToPath):"
				Say "  [Environment]::SetEnvironmentVariable('Path', [Environment]::GetEnvironmentVariable('Path', 'User') + ';$dir', 'User')"
			}
		}
		Check-Autodoc
		Say ""
		Say "Done. To update AutoCode, run this installer again."
	} catch {
		if ($script:AutocodeExit -eq 0) { $script:AutocodeExit = 4 }
		[Console]::Error.WriteLine("install-autocode: $_")
	} finally {
		if ($lock) { $lock.Dispose() }
		if ($made -and (Test-Path -LiteralPath $dir) -and @(Get-ChildItem -LiteralPath $dir -Force).Count -eq 0) { Remove-Item -LiteralPath $dir -Force -ErrorAction SilentlyContinue }
		Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
	}
}
if ($PSCommandPath) { exit $script:AutocodeExit } # not in iex, where it would close the user's terminal
