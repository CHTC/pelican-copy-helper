package main

import (
	"fmt"
	"strings"
)

// buildSubmitFile renders the copy job's submit description.
func buildSubmitFile(src, dst, srcSvc, dstSvc string, diskMB uint64) string {
	services := srcSvc
	if dstSvc != srcSvc {
		services += ", " + dstSvc
	}
	var b strings.Builder
	fmt.Fprintf(&b, "executable = /bin/true\n")
	fmt.Fprintf(&b, "transfer_executable = false\n")
	fmt.Fprintf(&b, "universe = vanilla\n\n")
	fmt.Fprintf(&b, "use_oauth_services = %s\n\n", services)
	fmt.Fprintf(&b, "src = %s\n", src)
	fmt.Fprintf(&b, "dst = %s\n", dst)
	fmt.Fprintf(&b, "transfer_input_files = $(src)\n")
	fmt.Fprintf(&b, "My.TransferInputRemaps = \"$BASENAME(src) = transfer.dat\"\n\n")
	fmt.Fprintf(&b, "transfer_output_files = transfer.dat\n")
	fmt.Fprintf(&b, "transfer_output_remaps = \"transfer.dat = $(dst)\"\n\n")
	fmt.Fprintf(&b, "log = out/copy-$(ClusterId).$(ProcId).log\n")
	fmt.Fprintf(&b, "output = out/copy-$(ClusterId).$(ProcId).out\n")
	fmt.Fprintf(&b, "error = out/copy-$(ClusterId).$(ProcId).err\n\n")
	fmt.Fprintf(&b, "request_cpus = 1\n")
	fmt.Fprintf(&b, "request_memory = 128MB\n")
	fmt.Fprintf(&b, "request_disk = %dMB\n\n", diskMB)
	fmt.Fprintf(&b, "queue\n")
	return b.String()
}
