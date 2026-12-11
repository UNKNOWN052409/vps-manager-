[CmdletBinding()]
param()

# Future read-only evidence-reader rerun. Does not rerun the experiment.
# The verifier's default evidence and source roots are pinned in its source.
$ErrorActionPreference = 'Stop'
$verifierPath = Join-Path $PSScriptRoot 'verify_bundle.v3.py'
$payload = [Convert]::ToBase64String([IO.File]::ReadAllBytes($verifierPath))
$remoteCommand = "python3 -B -c 'import base64;exec(compile(base64.b64decode(`"$payload`"),`"<independent-v3>`",`"exec`"))'"
& 'C:\Users\Unkno\.local\bin\ms-offload.ps1' -NoSync -Head $remoteCommand
if ($LASTEXITCODE -ne 0) {
    throw "Evidence-reader transport exited $LASTEXITCODE. Do not loop-retry."
}
