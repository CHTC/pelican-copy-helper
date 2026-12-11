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
// directory, for a submission to the local schedd. A remote submission spools
// the script from memory under its base name instead (see remoteScriptName).
const scriptPath = "out/process.sh"

// remoteScriptName is the job's executable when it is spooled to a remote schedd.
const remoteScriptName = "process.sh"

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

{{if .Remote -}}
# Spooled: stdout and stderr stay in the schedd's spool (see condor_transfer_data).
output = copy-$(ClusterId).$(ProcId).out
error = copy-$(ClusterId).$(ProcId).err
{{- else -}}
log = out/copy-$(ClusterId).$(ProcId).log
output = out/copy-$(ClusterId).$(ProcId).out
error = out/copy-$(ClusterId).$(ProcId).err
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
	SrcService, DstService string // OAuth service names for the credentials
	DiskMB                 uint64 // request_disk, in MB
	Checksum               bool   // also produce <dst>.sha256sum
	Remote                 bool   // submitted with spooling to a remote schedd
}

// Script is the path of the job's executable.
func (p submitParams) Script() string {
	if p.Remote {
		return remoteScriptName
	}
	return scriptPath
}

// Services is the use_oauth_services value: the source and destination
// services, listed once if they are the same.
func (p submitParams) Services() string {
	if p.DstService == p.SrcService {
		return p.SrcService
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
