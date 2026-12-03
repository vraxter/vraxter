<#
.SYNOPSIS
  1-Command Coordinated Release Orchestrator for the Vraxter Ecosystem.
.DESCRIPTION
  Inspects core, sdks, hub, ui, and vraxter in topological dependency order,
  auto-detects repos with unreleased commits since their latest v* tag, runs
  CGO_ENABLED=0 verification gates, auto-bumps dependent go.mod versions (zero
  local replace directives), creates annotated SemVer tags (including Go
  submodule tags go/vX.Y.Z and client/vX.Y.Z), and pushes tags so GitHub Actions
  builds and publishes all cross-platform static binaries automatically.
.EXAMPLE
  .\scripts\release.ps1 -Version v1.2.0 -DryRun
  .\scripts\release.ps1 -Version v1.2.0
  .\scripts\release.ps1 -Version v1.2.0 -All
#>
param(
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$')]
    [string]$Version,

    [switch]$All,
    [switch]$DryRun,
    [string]$WorkspaceRoot = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$env:CGO_ENABLED = "0"
$env:GOPRIVATE = "github.com/vraxter/*"

$repos = @(
    @{ Key = "core";    Dir = "vraxter-core"; Gh = "vraxter/core";    SubTags = @();         TestCmd = "buf lint && go vet ./... && go test -count=1 ./pkg/... ./cmd/... ./internal/transport ./internal/llm" }
    @{ Key = "sdks";    Dir = "sdks";         Gh = "vraxter/sdks";    SubTags = @("go");     TestCmd = "go test -C go -count=1 ./... && go test -C cmd/vxpkg -count=1 ./..." }
    @{ Key = "hub";     Dir = "hub";          Gh = "vraxter/hub";     SubTags = @("client"); TestCmd = "go test -C client -count=1 ./... && go test -C cmd/vxhub -count=1 ./..." }
    @{ Key = "ui";      Dir = "ui";           Gh = "vraxter/ui";      SubTags = @();         TestCmd = "go vet ./... && go test -count=1 ./..." }
    @{ Key = "vraxter"; Dir = "vraxter";      Gh = "vraxter/vraxter"; SubTags = @();         TestCmd = "" }
)

function Get-RepoPath($dir) { Join-Path $WorkspaceRoot $dir }

function Get-LatestVersionTag($path) {
    $t = (git -C $path tag -l "v*" --sort=-v:refname | Select-Object -First 1)
    if ($null -eq $t) { return "" }
    return "$t".Trim()
}

function Has-UnreleasedChanges($path) {
    $lastTag = Get-LatestVersionTag $path
    if ([string]::IsNullOrWhiteSpace($lastTag)) {
        $commits = (git -C $path rev-list --count HEAD)
        return ([int]$commits -gt 0)
    }
    $ahead = (git -C $path rev-list --count "$lastTag..HEAD")
    return ([int]$ahead -gt 0)
}

Write-Host "=== Vraxter Coordinated Release Orchestrator ($Version) ===" -ForegroundColor Cyan
Write-Host "Workspace: $WorkspaceRoot | DryRun: $DryRun | All: $All`n"

$released = @{}

foreach ($r in $repos) {
    $p = Get-RepoPath $r.Dir
    if (-not (Test-Path (Join-Path $p ".git"))) {
        Write-Host "[SKIP] $($r.Key): repository not found at $p" -ForegroundColor DarkYellow
        continue
    }

    $branch = (git -C $p rev-parse --abbrev-ref HEAD).Trim()
    $dirty = (git -C $p status --short | Measure-Object).Count
    if ($branch -ne "main") {
        throw "$($r.Key) is on branch '$branch' (must be on 'main')."
    }
    if ($dirty -gt 0) {
        throw "$($r.Key) has $dirty uncommitted change(s). Commit or stash first."
    }

    git -C $p fetch --tags --quiet

    $tagExists = (git -C $p tag -l $Version)
    if (-not [string]::IsNullOrWhiteSpace($tagExists)) {
        Write-Host "[SKIP] $($r.Key): tag $Version already exists." -ForegroundColor DarkGray
        continue
    }

    $needsDepBump = $false
    if ($r.Key -eq "ui" -and $released.ContainsKey("core")) { $needsDepBump = $true }
    if ($r.Key -eq "vraxter" -and (Test-Path (Join-Path $p "go.mod")) -and ($released.ContainsKey("core") -or $released.ContainsKey("ui") -or $released.ContainsKey("hub"))) {
        $needsDepBump = $true
    }

    $changed = Has-UnreleasedChanges $p
    if (-not $All -and -not $changed -and -not $needsDepBump) {
        $last = Get-LatestVersionTag $p
        Write-Host "[UNCHANGED] $($r.Key) (at $last) — skipping." -ForegroundColor DarkGray
        continue
    }

    Write-Host ">>> Releasing $($r.Gh) @ $Version (changed=$changed, depBump=$needsDepBump)" -ForegroundColor Green

    if ($DryRun) {
        $released[$r.Key] = $Version
        continue
    }

    # Auto-bump dependent Go module versions cleanly (no local replace directives)
    if ($r.Key -eq "ui" -and $released.ContainsKey("core")) {
        Push-Location $p
        try {
            go get "github.com/vraxter/core@$Version"
            go mod tidy
            if ((git status --short go.mod go.sum | Measure-Object).Count -gt 0) {
                git add go.mod go.sum
                git commit -m "build(deps): bump github.com/vraxter/core to $Version"
                git push origin main
            }
        } finally { Pop-Location }
    }

    if ($r.Key -eq "vraxter" -and (Test-Path (Join-Path $p "go.mod")) -and $needsDepBump) {
        Push-Location $p
        try {
            if ($released.ContainsKey("core")) { go get "github.com/vraxter/core@$Version" }
            if ($released.ContainsKey("ui"))   { go get "github.com/vraxter/ui@$Version" }
            if ($released.ContainsKey("hub"))  { go get "github.com/vraxter/hub/client@$Version" }
            go mod tidy
            if ((git status --short go.mod go.sum | Measure-Object).Count -gt 0) {
                git add go.mod go.sum
                git commit -m "build(deps): align ecosystem modules to $Version"
                git push origin main
            }
        } finally { Pop-Location }
    }

    # Run local fast verification gate before tagging
    if ($r.Key -eq "core") {
        Push-Location $p
        try {
            buf lint
            go vet ./...
            go test -count=1 ./pkg/... ./cmd/... ./internal/transport ./internal/llm
        } finally { Pop-Location }
    } elseif ($r.Key -eq "sdks") {
        Push-Location (Join-Path $p "go"); go test -count=1 ./...; Pop-Location
        Push-Location (Join-Path $p "cmd\vxpkg"); go test -count=1 ./...; Pop-Location
    } elseif ($r.Key -eq "hub") {
        Push-Location (Join-Path $p "client"); go test -count=1 ./...; Pop-Location
        Push-Location (Join-Path $p "cmd\vxhub"); go test -count=1 ./...; Pop-Location
    } elseif ($r.Key -eq "ui") {
        Push-Location $p
        try {
            go vet ./...
            go test -count=1 ./...
        } finally { Pop-Location }
    } elseif ($r.Key -eq "vraxter" -and (Test-Path (Join-Path $p "go.mod"))) {
        Push-Location $p
        try {
            go vet ./...
            go test -count=1 ./...
        } finally { Pop-Location }
    }

    # Tag root + Go submodule tags and push (GitHub Actions release.yml builds all 4 platforms)
    $tagsToPush = @($Version)
    git -C $p tag -a $Version -m "Release $Version ($($r.Gh))"
    foreach ($sub in $r.SubTags) {
        $subTag = "$sub/$Version"
        git -C $p tag -a $subTag -m "Go module $sub $Version"
        $tagsToPush += $subTag
    }
    git -C $p push origin main
    git -C $p push origin @tagsToPush
    $released[$r.Key] = $Version
    Write-Host "    Published tags [$($tagsToPush -join ', ')] -> https://github.com/$($r.Gh)/releases/tag/$Version" -ForegroundColor Cyan
}

Write-Host "`n=== Summary ===" -ForegroundColor Cyan
if ($released.Count -eq 0) {
    Write-Host "No repositories needed a release for $Version."
} else {
    foreach ($k in $released.Keys) {
        Write-Host ("  - {0,-10} -> {1}" -f $k, $released[$k])
    }
    if (-not $DryRun) {
        Write-Host "`nGitHub Actions release workflows are now building static binaries & SHA256SUMS.txt."
    }
}
