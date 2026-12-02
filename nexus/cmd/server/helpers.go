// Package main — see main.go for server entry point.
package main

import (
	"strings"
)

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func emptyIf(ok bool, blocker string) []string {
	if ok {
		return nil
	}
	return []string{blocker}
}

func safeDiv(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return a / b
}

func nextBestAction(alive, linuxAlive int) string {
	if alive == 0 {
		return "Connect a Cell: run a VPS agent, edge device, or container with 'fabric connect'"
	}
	if linuxAlive == 0 {
		return "Add a Linux VPS Cell to unlock WireGuard VPN: install the Cell agent on a real Linux VPS"
	}
	return "All 7 pillars live. Try: fabric cognition status | fabric transport status | fabric fabric status | fabric semantic status | fabric dobj status"
}

func selectNotebookImage(gpu bool) string {
	if gpu {
		return "jupyter/pytorch-notebook:cuda-latest"
	}
	return "jupyter/datascience-notebook:latest"
}
