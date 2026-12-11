#!/usr/bin/env bash
# Run only through the main ms-cluster batch. No retry or source replacement.
set -eu
artifact_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repository=$(CDPATH= cd -- "$artifact_dir/../../../.." && pwd)
cd "$repository"

case "${1:-}" in
  baseline)
    python3 "$artifact_dir/baseline-overlay.py" > "$artifact_dir/baseline-overlay.generated.json"
    # Expected exit 1 with observable telemetry assertion failures, not a build
    # or toolchain failure. Preserve output in the main batch's evidence log.
    exec go test -overlay="$artifact_dir/baseline-overlay.generated.json" -count=1 -timeout=120s -run '^TestTelemetryReality' ./nexus/internal/dashboard
    ;;
  repaired)
    # One focused run covers the new behavior plus affected existing contracts.
    exec go test -race -count=1 -timeout=120s -run '^Test(TelemetryReality.*|MetricUnknownIsNotKnownZero|LocalPeerAggregationUsesOnePopulationAndUnits|AggregationInvariantUnderLocalPeerPartition|ReportedByteOverflowAndUnknownDetailRate|PeerExplicitUnknownAndLocalExportIsolation|NodeDetailUsesMeasuredDeltaWindow|PeerTrueFlagsCannotInventSampleProvenance|ServeMesh_Empty|MeshGroupsEmpty|MeshOverlay|ServeStats_Empty|ServeStats_NonPrimary|StatsPeerIntegration|MeshStruct)$' ./nexus/internal/dashboard
    ;;
  *)
    printf 'usage: bash %s baseline|repaired\n' "$0" >&2
    exit 2
    ;;
esac
