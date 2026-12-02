package main

import (
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/omega-vps/protocol"
)

func cmdRuntime(args []string) {
	if len(args) == 0 {
		cmdRuntimeList()
		return
	}
	switch args[0] {
	case "list", "ls":
		cmdRuntimeList()
	case "info":
		if len(args) < 2 {
			fmt.Fprintf(os.Stderr, "Usage: omegavps runtime info <type>\n")
			os.Exit(1)
		}
		cmdRuntimeInfo(args[1])
	default:
		cmdRuntimeInfo(args[0])
	}
}

func cmdRuntimeList() {
	runtimes := protocol.AllRuntimes()
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintf(w, "TYPE\tNAME\tGPU\tEXEC\tPERSISTENT\tMAX\tDESCRIPTION\n")
	fmt.Fprintf(w, "----\t----\t---\t----\t----------\t---\t-----------\n")
	for _, r := range runtimes {
		gpu := "✗"
		if r.Caps.SupportsGPU {
			gpu = "✓"
		}
		exec := "✓"
		if !r.Caps.SupportsExec {
			exec = "✗"
		}
		pers := "✓"
		if !r.Caps.SupportsPersistent {
			pers = "✗"
		}
		max := fmt.Sprintf("%d", r.Caps.MaxConcurrent)
		if r.Caps.MaxConcurrent == 0 {
			max = "∞"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Type, r.Name, gpu, exec, pers, max, r.Description)
	}
	w.Flush()
}

func cmdRuntimeInfo(typeStr string) {
	wt := protocol.WorkloadType(typeStr)
	r := protocol.GetRuntime(wt)
	if r == nil {
		fmt.Fprintf(os.Stderr, "Unknown runtime: %s\n", typeStr)
		fmt.Fprintf(os.Stderr, "Valid types: ")
		for _, rt := range protocol.AllRuntimes() {
			fmt.Fprintf(os.Stderr, "%s ", rt.Type)
		}
		fmt.Fprintf(os.Stderr, "\n")
		os.Exit(1)
	}
	fmt.Printf("Runtime: %s\n", r.Name)
	fmt.Printf("  Type:         %s\n", r.Type)
	fmt.Printf("  Version:      %s\n", r.Version)
	fmt.Printf("  Description:  %s\n", r.Description)
	fmt.Printf("  Capabilities:\n")
	fmt.Printf("    Exec:       %v\n", r.Caps.SupportsExec)
	fmt.Printf("    Tunnel:     %v\n", r.Caps.SupportsTunnel)
	fmt.Printf("    Files:      %v\n", r.Caps.SupportsFiles)
	fmt.Printf("    GPU:        %v\n", r.Caps.SupportsGPU)
	fmt.Printf("    Persistent: %v\n", r.Caps.SupportsPersistent)
	fmt.Printf("    Max Concur: %d\n", r.Caps.MaxConcurrent)
	fmt.Printf("    Needs Deploy Binary: %v\n", r.Caps.NeedsBinaryDeploy)
}
