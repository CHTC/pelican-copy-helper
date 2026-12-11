package main

import (
	_ "embed"
	"strings"
	"text/template"
)

// processScript is the job's executable; it is written to scriptPath before submitting.
//
//go:embed process.sh
var processScript []byte

// scriptPath is where processScript is written, relative to the working
// directory, for a submission without spooling. A spooled submission uploads
// the script from memory under its base name instead (see spoolScriptName).
const scriptPath = "out/process.sh"

// spoolScriptName is the job's executable when it is spooled to the schedd.
const spoolScriptName = "process.sh"

var submitTmpl = template.Must(template.New("submit").Parse(`executable = {{.Script}}
universe = vanilla
{{- if .Checksum}}
arguments = "--checksum"
{{- end}}

use_oauth_services = {{.Services}}

src = {{.Src}}
dst = {{.Dst}}
transfer_input_files = $(src)
My.TransferInputRemaps = "$BASENAME(src) = transfer.dat"

{{if .Checksum -}}
transfer_output_files = transfer.dat, transfer.dat.sha256sum
transfer_output_remaps = "transfer.dat = $(dst); transfer.dat.sha256sum = $(dst).sha256sum"
{{- else -}}
transfer_output_files = transfer.dat
transfer_output_remaps = "transfer.dat = $(dst)"
{{- end}}

{{if .Spool -}}
# Spooled: stdout and stderr stay in the schedd's spool (see condor_transfer_data).
output = copy-$(ClusterId).$(ProcId).out
error = copy-$(ClusterId).$(ProcId).err
{{- else -}}
# Organized output: stdout, stderr, and any output not sent to a URL land in
# out/<ClusterId>/<JobId>/. The user log is outside organized output, so it
# names that directory itself (HTCondor creates it when writing the log).
organized_output = true
organized_output_directory = out
organized_output_pattern = $(ClusterId)/$(JobId)
log = out/$(ClusterId)/$(JobId)/copy.log
output = copy.out
error = copy.err
{{- end}}

request_cpus = 1
request_memory = 128MB
request_disk = {{.DiskMB}}MB

queue
`))

// submitParams holds the inputs to the copy job's submit file. It is also the
// data passed to submitTmpl; the template uses Script and Services alongside the
// plain fields.
type submitParams struct {
	Src, Dst               string // source and destination object URLs
	SrcService, DstService string // OAuth service names for the credentials; SrcService is "" for a public source
	DiskMB                 uint64 // request_disk, in MB
	Checksum               bool   // also produce <dst>.sha256sum
	Spool                  bool   // submitted with spooling (condor_submit -spool)
}

// Script is the path of the job's executable.
func (p submitParams) Script() string {
	if p.Spool {
		return spoolScriptName
	}
	return scriptPath
}

// Services is the use_oauth_services value: the source and destination
// services, listed once if they are the same. A public source has none.
func (p submitParams) Services() string {
	if p.SrcService == "" || p.DstService == p.SrcService {
		return p.DstService
	}
	return p.SrcService + ", " + p.DstService
}

// buildSubmitFile renders the copy job's submit description.
func buildSubmitFile(p submitParams) string {
	var b strings.Builder
	if err := submitTmpl.Execute(&b, p); err != nil {
		panic(err) // template and data are fixed; cannot fail
	}
	return b.String()
}
