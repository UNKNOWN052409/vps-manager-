# Developer entry points

The workspace modules and toolchain version are declared in [go.work](go.work). [scripts/check.py](scripts/check.py) provides module discovery, policy, build, vet and test commands; its command-line help lists the options. [Makefile](Makefile) provides shortcuts. CI is defined in [.github/workflows/ci.yml](.github/workflows/ci.yml).

Use the source declarations for API signatures. [scripts/audit/package_graph.go](scripts/audit/package_graph.go) generates a package/import inventory including tests and platform-specific source files. Runtime configuration and operating procedures are in [README.md](README.md), [sentry/README.md](sentry/README.md) and [SECURITY.md](SECURITY.md).

The instruction audit, measured ablation, executed checks and explicitly unverified requirements are recorded in [audit/context/report.md](audit/context/report.md). Historical vault reports describe earlier snapshots.
