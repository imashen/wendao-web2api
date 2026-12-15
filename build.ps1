$ErrorActionPreference = 'Stop'
Set-Location -LiteralPath $PSScriptRoot

$goCommand = Get-Command go -ErrorAction SilentlyContinue
if (-not $goCommand) {
    Write-Host 'Go 1.24 or newer is required: https://go.dev/dl/'
    exit 1
}

New-Item -ItemType Directory -Force -Path dist | Out-Null
$output = Join-Path 'dist' 'wendao-web2api-windows-amd64.exe'
& $goCommand.Source build -trimpath -ldflags '-s -w -X main.version=0.4.0' -o $output .
if ($LASTEXITCODE -ne 0) {
    exit $LASTEXITCODE
}

$hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $output).Hash.ToLower()
Set-Content -LiteralPath 'dist\SHA256SUMS.txt' -Value "$hash  wendao-web2api-windows-amd64.exe" -Encoding ascii
Write-Host "Built $output"
Write-Host "SHA256 $hash"
