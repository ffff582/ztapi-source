param([Parameter(Mandatory)][string]$Evidence,
      [ValidateSet('indexes','packages')][string]$Phase='indexes')
$ErrorActionPreference='Stop'
$root=(Resolve-Path $Evidence).Path
$tasks=@()
if($Phase -eq 'indexes'){
    foreach($suite in 'noble','noble-updates','noble-security'){
        $signed=Join-Path $root "provenance/$suite.InRelease"
        [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($signed))|Out-Null
        if(![IO.File]::Exists($signed)){
            & curl.exe -q -fsS --max-time 60 --retry 2 -o "$signed.partial" "https://archive.ubuntu.com/ubuntu/dists/$suite/InRelease"
            if($LASTEXITCODE -ne 0){throw 'release download failed'}
            [IO.File]::Move("$signed.partial",$signed)
        }
        $linuxPath=(& wsl.exe -d ZTAPIRunner --exec wslpath -u ($signed.Replace('\','/'))).Trim()
        if($LASTEXITCODE -ne 0){throw 'cannot resolve WSL release path'}
        $status=& wsl.exe -d ZTAPIRunner --exec env -i PATH=/usr/bin:/bin HOME=/nonexistent gpgv --keyring /usr/share/keyrings/ubuntu-archive-keyring.gpg --status-fd 1 $linuxPath 2>$null
        if($LASTEXITCODE -ne 0 -or !($status -match '^\[GNUPG:\] VALIDSIG F6ECB3762474EDA9D21B7022871920D1991BC93C ')){throw 'unexpected Ubuntu signature'}
        $text=[IO.File]::ReadAllText($signed)
        $shaPart=[regex]::Match($text,'(?ms)^SHA256:\r?\n((?: [^\n]+\n)+)').Groups[1].Value
        $dist=Join-Path $root "signed-mirror/dists/$suite"
        [IO.Directory]::CreateDirectory($dist)|Out-Null
        [IO.File]::Copy($signed,(Join-Path $dist 'InRelease'),$true)
        foreach($component in 'main','universe'){
            $rel="$component/binary-amd64/Packages.xz"
            $m=[regex]::Match($shaPart,"(?m)^ ([0-9a-f]{64})\s+([0-9]+)\s+$([regex]::Escape($rel))\s*$")
            if(!$m.Success){throw "InRelease lacks $rel"}
            $sha=$m.Groups[1].Value
            $tasks+=@{dest=(Join-Path $dist $rel);sha=$sha;size=[long]$m.Groups[2].Value;
                paths=@("dists/$suite/$component/binary-amd64/by-hash/SHA256/$sha","dists/$suite/$rel")}
        }
    }
}else{
    foreach($r in (Get-Content -Raw "$root/provenance/downloads.json"|ConvertFrom-Json)){
        if($r.filename -notmatch '^pool/[a-zA-Z0-9+._~%/-]+\.deb$' -or $r.filename.Contains('..') -or
            $r.name -notmatch '^[a-zA-Z0-9+._~%:-]+\.deb$' -or $r.sha256 -notmatch '^[a-f0-9]{64}$'){throw 'bad package download plan'}
        $tasks+=@{dest=(Join-Path $root "downloads/$($r.name)");sha=$r.sha256;size=[long]$r.size;paths=@($r.filename)}
    }
}
$tasks | ForEach-Object -ThrottleLimit 4 -Parallel {
    $ErrorActionPreference='Stop'
    $t=$_
    $hash={param($p)(Get-FileHash -LiteralPath $p -Algorithm SHA256).Hash.ToLowerInvariant()}
    [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($t.dest))|Out-Null
    if([IO.File]::Exists($t.dest) -and (& $hash $t.dest) -eq $t.sha){return}
    $tmp=$t.dest+'.part.'+[guid]::NewGuid().ToString('N')
    try{
        foreach($server in 'https://archive.ubuntu.com/ubuntu/','https://security.ubuntu.com/ubuntu/'){
            foreach($rel in $t.paths){
                & curl.exe -q -fsS --globoff --connect-timeout 8 --max-time 120 --retry 1 --retry-all-errors -o $tmp ($server+$rel)
                if($LASTEXITCODE -eq 0 -and [IO.FileInfo]::new($tmp).Length -eq $t.size -and (& $hash $tmp) -eq $t.sha){
                    [IO.File]::Move($tmp,$t.dest,$true)
                    return
                }
            }
        }
        throw ('signed content unavailable: '+[IO.Path]::GetFileName($t.dest))
    }finally{if([IO.File]::Exists($tmp)){[IO.File]::Delete($tmp)}}
}
foreach($t in $tasks){if(![IO.File]::Exists($t.dest) -or (Get-FileHash -LiteralPath $t.dest).Hash.ToLowerInvariant() -ne $t.sha){throw 'incomplete verified mirror'}}
Write-Output ("Verified {0} {1} against declared SHA-256" -f $tasks.Count,$Phase)
