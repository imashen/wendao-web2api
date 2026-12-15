$ErrorActionPreference = 'Stop'
Set-Location -LiteralPath $PSScriptRoot

$uvCommand = Get-Command uv -ErrorAction SilentlyContinue
if ($uvCommand) {
    $uvPath = $uvCommand.Source
} else {
    $uvPath = Join-Path $env:USERPROFILE '.local\bin\uv.exe'
    if (-not (Test-Path -LiteralPath $uvPath)) {
        Write-Host 'uv was not found. Install it once: https://docs.astral.sh/uv/'
        Read-Host 'Press Enter to close'
        exit 1
    }
}

Write-Host 'Starting WenDao Web2API...'
Write-Host 'If the cached login is valid, no QR scan is needed.'
Write-Host 'If it is missing or expired, Edge opens the local QR login page automatically.'
Write-Host 'Keep this window open. Press Ctrl+C to stop.'
Write-Host ''

& $uvPath run --python 3.12 --with-requirements requirements.txt python run.py
if ($LASTEXITCODE -ne 0) {
    Read-Host 'Gateway stopped with an error. Press Enter to close'
}
exit $LASTEXITCODE
