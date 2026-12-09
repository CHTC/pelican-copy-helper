Pelican Copy Helper
-------------------

Command-line utility that facilitates copying Pelican objects via an intermediary HTCondor job.


## Installation

Building `pelican-copy-helper` requires a local installation of Go >= 1.26:

```bash
go build -o pelican-copy-helper .
```

`pelican-copy-helper` must be run on a system with the `pelican` >=26.0 client binaries installed.
See [Install Pelican](https://docs.pelicanplatform.org/install) for instructions. 

## Usage

```
./pelican-copy-helper --help
usage: ./pelican-copy-helper [flags] <input-url> <output-url>

Utility to facilitate pelican object copies via an htcondor job.

  -checksum
    	also write a SHA-256 checksum of the object next to the output as <output>.sha256sum
  -input-cred string
    	path to a JWT read credential for the input (skips Pelican token acquisition)
  -output-cred string
    	path to a JWT write credential for the output (skips Pelican token acquisition)
  -size string
    	size of the object to transfer, e.g. 25M or 2G (optional; looked up via Pelican if omitted)
```

## Process

`pelican-copy-helper` combines existing Pelican and HTCondor tooling to facilitate copying an object between
two Pelican object names. Copies are performed as follows:

- Based on the user-supplied object paths, the copy helper walks the user through an OIDC device flow 
  to obtain credentials for both the source and the destination using the Pelican client library

- The copy helper determines the disk requirements for the copy job via a Pelican object stat on the
  source object

- The copy helper supplies both obtained credentials to the local htcondor credd.
  
- The copy helper prepares an htcondor submit description file that remaps the input object to the 
  output object via `My.TransferInputRemaps` and `transfer_output_remaps`, specifying the obtained 
  credentials and required disk space from previous steps. 

- The copy helper submits the htcondor job to the local schedd. When run, the job performs optional
  additional processing on the copied object via the lightweight `process.sh` script.

- The copy helper outputs the cluster ID of the submitted job, allowing the user to interact with it via
  the htcondor CLI tools.

## Testing

Unit tests run with `make test`. `make integration-test` runs the copy helper end to end
against a throwaway Pelican federation (director, registry, and a POSIXv2 origin with the
embedded issuer) and a single-node HTCondor pool with a credd, both started with Docker
Compose from `integration/`. It needs Docker with Compose v2.

The helper obtains its credentials through the real OAuth2 device-code flow. The test acts
as the user: it reads each device code from the helper's output and approves it through the
origin's web API as a test user. It then waits for the copy job and checks the copied object
and its checksum in the origin's storage. Set `PELICAN_IT_KEEP=1` to leave the containers
running afterwards for inspection (`docker compose -f integration/compose.yaml ...`).
