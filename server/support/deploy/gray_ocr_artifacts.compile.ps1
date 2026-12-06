param([Parameter(Mandatory)][string]$Evidence)
$ErrorActionPreference='Stop'
$server=(Resolve-Path "$PSScriptRoot/../..").Path
$checks=Join-Path $Evidence 'checks'
[IO.Directory]::CreateDirectory($checks) | Out-Null
$binary=Join-Path $checks 'telegram.test'
if(Test-Path -LiteralPath $binary){throw 'test executable exists'}
$virtual=Join-Path $server 'support/telegram/gray_ocr_artifact_linux_test.go'
if(Test-Path -LiteralPath $virtual){throw 'overlay collides with worktree'}
$replace=@{}
$replace[$virtual]=(Resolve-Path "$PSScriptRoot/gray_ocr_artifacts.test.go.in").Path
$overlay=Join-Path $checks 'overlay.json'
[IO.File]::WriteAllText($overlay,(@{Replace=$replace}|ConvertTo-Json),[Text.UTF8Encoding]::new($false))
$env:GOCACHE='E:/ZTAPI/cache/go-build'
$env:GOMODCACHE='E:/ZTAPI/cache/go-mod'
$env:GOTMPDIR='E:/ZTAPI/cache/tmp'
$env:TMP=$env:GOTMPDIR
$env:TEMP=$env:GOTMPDIR
$env:GOPROXY='off'
$env:GOSUMDB='off'
$env:GOVCS='*:off'
$env:GONOPROXY='none'
$env:GOTOOLCHAIN='local'
$env:GOFLAGS=''
$env:GOOS='linux'
$env:GOARCH='amd64'
$env:CGO_ENABLED='0'
$env:GOMAXPROCS='2'
Get-ChildItem Env: -Name | Where-Object { $_ -match 'LIVE' } | ForEach-Object { [Environment]::SetEnvironmentVariable($_,$null,'Process') }
Push-Location $server
try{
    $hash={param($p)(Get-FileHash -Algorithm SHA256 -LiteralPath $p).Hash.ToLowerInvariant()}
    $source=Join-Path $server 'support/telegram/ocr.go'
    $adapter=& $hash $source
    $test=& $hash $replace[$virtual]
    & go test -mod=readonly -buildvcs=false -p 2 -c "-overlay=$overlay" -o $binary ./support/telegram
    if($LASTEXITCODE -ne 0){throw 'offline Go cross compilation failed'}
    if((& $hash $source) -ne $adapter -or (& $hash $replace[$virtual]) -ne $test){throw 'OCR sources changed during compilation'}
    $record=@{adapter_sha256=$adapter; test_sha256=$test; binary_sha256=(& $hash $binary); go=(& go version); arch='linux/amd64'; cgo=$false}
    [IO.File]::WriteAllText((Join-Path $checks 'build.json'),($record|ConvertTo-Json),[Text.UTF8Encoding]::new($false))
    Get-FileHash -Algorithm SHA256 -LiteralPath $binary
}finally{Pop-Location}
