Pelican Copy Helper
-------------------

Command-line utility that facilitates copying Pelican objects via an intermediary HTCondor job.


## Installation

Building `pelican-copy-helper` requires a local installation of Go >= 1.26:

```bash
make build
```

## Usage

```
./pelican-copy-helper --help
usage: ./pelican-copy-helper [flags] <input-url> <output-url>

Utility to facilitate pelican object copies via an htcondor job.

  -checksum
    	also write a SHA-256 checksum of the object next to the output as <output>.sha256sum
  -credd string
    	address of a remote credd to store credentials with: host[:port] or a sinful string such as <host:9618?sock=credd> (default: the local credd)
  -input-cred string
    	path to a JWT read credential for the input (skips Pelican token acquisition)
  -output-cred string
    	path to a JWT write credential for the output (skips Pelican token acquisition)
  -prepare-creds
    	only run the Pelican token fetches (to cache credentials) and exit; does not stat the source or touch the credd
  -schedd string
    	address of a remote schedd to submit to: host[:port] or a sinful string (default: the local schedd)
  -size string
    	size of the object to transfer, e.g. 25M or 2G (optional; looked up via Pelican if omitted)
  -spool
    	spool the job's files to the schedd, like condor_submit -spool, instead of using local paths (default: true if -schedd or -credd is given)
  -subscribe
    	treat <input-url> and <output-url> as directories: listen for objects created or modified under <input-url> (via the source origin's notifications) and copy each to the same relative path under <output-url>, until interrupted
  -subscribe-depth int
    	with -subscribe, how many levels below <input-url> to copy objects from; objects directly in it are one level down (default 1)
```

### Remote schedd and credd

By default the helper uses the schedd and credd of the local HTCondor installation. To run it on
a machine that is not an access point, name the access point's daemons with `-schedd` and `-credd`:

```bash
./pelican-copy-helper -schedd '<ap.example.org:9618?sock=schedd>' -credd '<ap.example.org:9618?sock=credd>' \
    osdf:///ns/in.dat osdf:///ns/out.dat
```

- Each address is a sinful string, `host:port`, or a bare host (port 9618). A daemon behind a shared
  port needs the sinful form with its `sock` name; `condor_status -schedd -af MyAddress` on the
  access point shows the schedd's.
- `-credd` must be the credd on the schedd's machine, since that is where the job's shadow reads
  credentials. `-schedd` without `-credd` uses the local credd and prints a warning.
- The helper authenticates with the usual HTCondor client security settings. Without a local
  HTCondor configuration that means an IDTOKEN for your user from the access point
  (`condor_token_fetch` or your admin), placed in `~/.condor/tokens.d/`.
- With `-schedd` or `-credd`, the job is spooled (see below) unless you pass `-spool=false`, which
  only makes sense when the schedd's machine shares this machine's filesystem.

### Job output

Without spooling, the job script is written to `out/process.sh` and the job uses HTCondor's
`organized_output` to keep each job's files in its own directory, `out/<ClusterId>/<JobId>/`:

```
out/42/42.0/copy.log   # user log
out/42/42.0/copy.out   # stdout
out/42/42.0/copy.err   # stderr
```

The copied object (and its `.sha256sum`, with `-checksum`) goes straight to the output URL and is
never written there. With `-checksum`, the job also prints the checksum line to its stdout, so
`copy.out` shows it without fetching the `.sha256sum` object. Spooled jobs keep these files in the schedd's spool instead (see below).

### Spooling

With `-spool`, the job is submitted like `condor_submit -spool`: the job script is uploaded to the
schedd from memory and nothing is written locally (no `out/` directory). The job's stdout and stderr
stay in the schedd's spool (fetch them with `condor_transfer_data`), and the completed job stays in
the queue until then, for up to 10 days. Spooling is the default with `-schedd` or `-credd`, and can
also be used with the local schedd.

### Subscribing to new objects

> This feature depends on the object notifier in a fork of Pelican
> (`github.com/mwestphall/pelican`, branch `feat/object-notifier`), which `go.mod` substitutes for
> upstream Pelican. It lives on its own branch and is not merged into `main`.

With `-subscribe`, `<input-url>` and `<output-url>` are directories. The helper subscribes to the
source origin's notifications of objects created or modified under `<input-url>`, and copies each
announced object to the same path relative to `<output-url>`, submitting one job per object, until
interrupted:

```bash
./pelican-copy-helper -subscribe -subscribe-depth 2 -checksum \
    pelican://source-fed/ns/incoming pelican://dest-fed/ns/archive
```

- `-subscribe-depth` is how many levels below `<input-url>` to copy from (default 1, the objects
  directly in it). The source origin must advertise the `Notify` capability.
- Credentials are obtained interactively once, at startup. Before each notification is handled the
  helper fetches both tokens again (from Pelican's cache, refreshing where it can, or from
  `-input-cred`/`-output-cred`). If that fails, or takes more than 20 seconds because Pelican is
  waiting for a login or a password, the subscription stops with an error. Log in again (for
  example with `-prepare-creds`) and resubscribe.
- A notification that cannot be handled (failed credential refresh or failed submission) is not
  acknowledged, so the origin announces it again when you resubscribe with a token for the same
  subject. An anonymous subscription to a public source gets a new client ID each time and does not
  resume. An object whose size cannot be found (for example, one removed before it was copied) is
  skipped with a warning.
- When the origin ends a subscription that has run for at least a minute (as it does when the
  subscription's token expires), the helper refreshes its tokens and resubscribes.
- The output directory may not be within the input directory, or every copy would be announced
  and copied again.

## Process

`pelican-copy-helper` combines existing Pelican and HTCondor tooling to facilitate copying an object between
two Pelican object names. Copies are performed as follows:

- Based on the user-supplied object paths, the copy helper walks the user through an OIDC device flow 
  to obtain credentials for both the source and the destination using the Pelican client library.
  A source in a public namespace (one the director reports as not requiring a token) needs no read
  credential, so none is obtained or stored for it; the destination always gets a write credential.

- The copy helper determines the disk requirements for the copy job via a Pelican object stat on the
  source object

- The copy helper supplies both obtained credentials to the htcondor credd (local, or the one named
  by `-credd`).
  
- The copy helper prepares an htcondor submit description file that remaps the input object to the 
  output object via `My.TransferInputRemaps` and `transfer_output_remaps`, specifying the obtained 
  credentials and required disk space from previous steps. 

- The copy helper submits the htcondor job to the schedd (local, or the one named by `-schedd`).
  When run, the job performs optional
  additional processing on the copied object via the lightweight `process.sh` script.

- The copy helper outputs the cluster ID of the submitted job, allowing the user to interact with it via
  the htcondor CLI tools.

## Testing

Unit tests run with `make test`. `make integration-test` runs the copy helper end to end
against a throwaway Pelican federation (director, registry, and a POSIXv2 origin with the
embedded issuer) and a single-node HTCondor pool with a credd, both started with Docker
Compose from `integration/`. It needs Docker with Compose v2. The helper runs four times, each
time copying to its own output object: twice on the pool's access point using the local schedd and
credd, with and without `-spool`, and twice from a separate container with no HTCondor
installation, reaching the pool's schedd and credd with `-schedd` and `-credd` and authenticating
with an IDTOKEN the test issues from the pool. The last run copies from a public namespace on the
origin, so it obtains only a write credential.

The helper obtains its credentials through the real OAuth2 device-code flow. The test acts
as the user: it reads each device code from the helper's output and approves it through the
origin's web API as a test user. It then waits for the copy job and checks the copied object
and its checksum in the origin's storage. Set `PELICAN_IT_KEEP=1` to leave the containers
running afterwards for inspection (`docker compose -f integration/compose.yaml ...`).
