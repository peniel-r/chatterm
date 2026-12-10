param(
    [Parameter(ValueFromRemainingArguments = $true)]
    [string[]]$CliArgs
)

$ErrorActionPreference = "Stop"

$Binary = "whatsapp-tui.exe"
$Backend = "whatsapp-backend.exe"

function Show-Usage {
    Write-Host "Usage: .\run.ps1 [--build] [--run] [--stop] [--logout] [--help]"
    Write-Host ""
    Write-Host "Options:"
    Write-Host "  --build   Build the binaries without running"
    Write-Host "  --run     Run the app (builds automatically if needed)"
    Write-Host "  --stop    Stop the background WhatsApp backend"
    Write-Host "  --logout  Remove session data and log out"
    Write-Host "  --help    Show this help"
    exit 1
}

function Stop-Backend {
    if ((Test-Path "backend.addr") -and (Test-Path $Binary)) {
        try {
            & ".\$Binary" --stop | Out-Null
        } catch {
            # Ignore if not running
        }
    }
}

function Invoke-Build {
    $version = "dev"
    try {
        $v = git describe --tags --always --dirty 2>$null
        if ($LASTEXITCODE -eq 0 -and $v) {
            $version = $v.Trim()
        }
    } catch {}

    Write-Host ":: Building whatsapp-backend (Go)..."
    go build -ldflags "-X main.version=$version" -o $Backend ./cmd/whatsapp-backend
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    Write-Host ":: Building $Binary (Rust)..."
    $env:WHATSAPP_TUI_VERSION = $version
    cargo build --release --manifest-path tui/Cargo.toml
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    Copy-Item "tui\target\release\$Binary" $Binary -Force
    # A running backend is still the old build: stop it, the app starts the new one.
    Stop-Backend
    Write-Host ":: Build complete."
}

function Invoke-Run {
    if (-not (Test-Path $Binary) -or -not (Test-Path $Backend)) {
        Invoke-Build
    }
    & ".\$Binary"
    exit $LASTEXITCODE
}

function Invoke-Logout {
    Stop-Backend
    Write-Host ":: Removing session data..."
    Remove-Item -Force -ErrorAction SilentlyContinue `
        whatsapp.db, whatsapp.db-wal, whatsapp.db-shm, `
        messages.db, messages.db-wal, messages.db-shm
    Write-Host ":: Logged out. Run the app again to pair with a new QR code."
}

if (-not $CliArgs -or $CliArgs.Count -eq 0) {
    Invoke-Run
}

foreach ($arg in $CliArgs) {
    switch ($arg) {
        "--build" { Invoke-Build }
        "--run" { Invoke-Run }
        "--stop" { Stop-Backend }
        "--logout" { Invoke-Logout }
        "--help" { Show-Usage }
        "-h" { Show-Usage }
        default {
            Write-Host "Error: Unknown option '$arg'"
            Show-Usage
        }
    }
}
