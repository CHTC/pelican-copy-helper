//go:build integration

// Package integration runs pelican-copy-helper end to end against a local
// Pelican federation and HTCondor pool started with Docker Compose
// (compose.yaml). Run it with `make integration-test`; it needs Docker with
// Compose v2.
//
// The test covers three ways of running the helper, each as a subtest copying
// to its own output object:
//   - local: on the access point (the condor container), using the local
//     schedd and credd, as it does without -schedd and -credd;
//   - remote: in its own container, which has no HTCondor installation, using
//     -schedd and -credd to reach the pool's schedd and credd over the
//     network, authenticating with an IDTOKEN the pool issues for the submit
//     user;
//   - local-spool: as local, with -spool (and -size; see the test cases);
//   - public-source: as remote, copying from a public namespace, which
//     needs no read token (nor has an issuer to get one from).
//
// The helper acquires its credentials through the OAuth2 device-code flow
// against the origin's embedded issuer, as it would for a real user. The test
// stands in for that user: it watches the helper's output for device codes
// and approves each one by logging in to the origin's web API as a test user,
// so no interaction is needed.
//
// Set PELICAN_IT_KEEP=1 to leave the containers running afterwards.
package integration

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	// Credentials of the issuer user in pelican/htpasswd. Tokens are scoped to
	// /data/<user>.
	issuerUser     = "testuser"
	issuerPassword = "integration-test"
	// The user that runs the helper (in either container) and owns the job.
	// Its IDTOKEN identity, used from the helper container, is
	// submitUser@uidDomain, which the pool maps to the local submitUser.
	submitUser = "submituser"
	uidDomain  = "condor" // UID_DOMAIN of the condor container: its hostname

	// The pool's schedd and credd, on the shared port under the socket names
	// condor/50-credd.conf gives them.
	scheddAddr = "<condor:9618?sock=schedd>"
	creddAddr  = "<condor:9618?sock=credd>"

	objectURL  = "pelican://pelican:8444"
	objectDir  = "/data/" + issuerUser // in the federation, and in the origin's storage
	srcURL     = objectURL + objectDir + "/input.txt"
	publicURL  = objectURL + "/public/input.txt" // the same object, in the public namespace
	submitHome = "/home/" + submitUser

	// The condor container's SPOOL.
	spoolDir = "/var/lib/condor/spool"

	// Where the condor credd keeps OAuth credentials (condor/50-credd.conf).
	credDir = "/var/lib/condor/oauth_credentials/" + submitUser
)

var (
	// The device-code prompt prints a verification URL carrying the code, or
	// the code alone on a line.
	userCodeRe = regexp.MustCompile(`user_code=([A-Z0-9-]+)|^\s*([A-Z0-9]{4,}-[A-Z0-9]{4,})\s*$`)
	clusterRe  = regexp.MustCompile(`submitted to cluster (\d+)\.`)
)

func TestCopyHelper(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not found")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	// Both containers bind-mount bin/pelican-copy-helper. Build it
	// statically so it does not depend on the host's libc.
	build := exec.CommandContext(ctx, "go", "build", "-o", "bin/pelican-copy-helper", "..")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building pelican-copy-helper: %v\n%s", err, out)
	}

	// Start from scratch, even if a previous run was kept.
	mustCompose(ctx, t, nil, "down", "-v", "--remove-orphans")
	t.Cleanup(func() {
		// ctx may have expired; cleanup gets its own.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if t.Failed() {
			dumpDiagnostics(ctx, t)
		}
		if os.Getenv("PELICAN_IT_KEEP") == "" {
			_, _ = compose(ctx, nil, "down", "-v", "--remove-orphans")
		}
	})
	t.Log("Starting the federation and the pool")
	mustCompose(ctx, t, nil, "up", "-d", "--build", "--wait", "--wait-timeout", "300")
	webAddr := strings.TrimSpace(mustCompose(ctx, t, nil, "port", "pelican", "8444"))

	// Seed the source object directly into the origin's storage.
	content := make([]byte, 64<<10)
	_, _ = rand.Read(content)
	mustCompose(ctx, t, bytes.NewReader(content), "exec", "-T", "pelican", "sh", "-c",
		"mkdir -p /data/"+issuerUser+" && cat > /data/"+issuerUser+"/input.txt && cp /data/"+issuerUser+"/input.txt /public/input.txt")

	// Give the helper an IDTOKEN for submitUser, signed with the pool's key, in
	// the default location for a client's tokens (~/.condor/tokens.d).
	token := mustCompose(ctx, t, nil, "exec", "-T", "condor", "condor_token_create", "-identity", submitUser+"@"+uidDomain)
	mustCompose(ctx, t, strings.NewReader(token), "exec", "-T", "helper", "sh", "-c",
		"umask 077 && mkdir -p ~/.condor/tokens.d && cat > ~/.condor/tokens.d/pool")

	for _, tc := range []struct {
		name string
		// The docker compose exec arguments that run a command as submitUser
		// in the container the helper runs in.
		exec []string
		// Flags choosing the schedd, the credd and spooling.
		flags []string
		// Whether the job should have been spooled.
		spooled bool
		// The object to copy, and how many credentials the helper stores
		// for it: a read and a write token, or only a write token when the
		// source is public.
		src   string
		creds int
	}{
		{"local", []string{"-u", submitUser, "-w", submitHome, "condor"}, nil, false, srcURL, 2},
		// Spooled by default, since the daemons are named.
		{"remote", []string{"helper"}, []string{"-schedd", scheddAddr, "-credd", creddAddr}, true, srcURL, 2},
		// The issuer allows each address a burst of 5 OAuth client
		// registrations, then 1 a minute. A run registers a client for each
		// of the read token, the source stat and the write token, so a
		// second run from the condor container passes -size, skipping the
		// stat, to stay within 3 + 2. It also runs last, after remote, so
		// the limit has had longest to refill.
		{"local-spool", []string{"-u", submitUser, "-w", submitHome, "condor"}, []string{"-spool", "-size", "64K"}, true, srcURL, 2},
		// From the helper container, whose budget has room for the one
		// registration (the write token) this needs.
		{"public-source", []string{"helper"}, []string{"-schedd", scheddAddr, "-credd", creddAddr}, true, publicURL, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := objectDir + "/output-" + tc.name + ".txt"
			// Each run must store its own credentials, not find the last one's.
			mustCompose(ctx, t, nil, "exec", "-T", "condor", "sh", "-c", "rm -f "+credDir+"/*")

			args := append(append([]string{"-checksum"}, tc.flags...), tc.src, objectURL+dst)
			cluster := runHelper(ctx, t, "https://"+webAddr, tc.exec, args)
			t.Logf("Helper submitted cluster %s", cluster)

			// A spooled job runs from the schedd's spool directory; any other
			// from where the helper ran. (The job is still queued: a spooled
			// one stays once completed, and the other cannot have finished.)
			iwd := strings.TrimSpace(mustCompose(ctx, t, nil, "exec", "-T", "condor", "condor_q", "-all", cluster, "-af", "Iwd"))
			if spooled := strings.HasPrefix(iwd, spoolDir+"/"); spooled != tc.spooled {
				t.Errorf("job Iwd = %q; want spooled = %v", iwd, tc.spooled)
			}

			// The helper stores one credential per token, each named after a
			// hash of its claims.
			creds := strings.Fields(mustCompose(ctx, t, nil, "exec", "-T", "condor", "sh", "-c", "cd "+credDir+" && ls"))
			credRe := regexp.MustCompile(`^pelican[0-9a-f]{12}\.use$`)
			ok := len(creds) == tc.creds
			for _, c := range creds {
				ok = ok && credRe.MatchString(c)
			}
			if !ok {
				t.Errorf("stored credentials = %q; want %d pelican<hash>.use files", creds, tc.creds)
			}

			waitForJob(ctx, t, cluster)

			got := mustCompose(ctx, t, nil, "exec", "-T", "pelican", "cat", dst)
			if got != string(content) {
				t.Errorf("output object differs from input (%d bytes, want %d)", len(got), len(content))
			}
			sum := sha256.Sum256(content)
			gotSum := strings.Fields(mustCompose(ctx, t, nil, "exec", "-T", "pelican", "cat", dst+".sha256sum"))
			if len(gotSum) == 0 || gotSum[0] != hex.EncodeToString(sum[:]) {
				t.Errorf("checksum file = %q; want %s", gotSum, hex.EncodeToString(sum[:]))
			}

			// The job prints the checksum line it writes (process.sh). Where its
			// stdout ends up depends on how it was submitted.
			var stdoutPath string
			if tc.spooled {
				// It stays in the spool until fetched with
				// condor_transfer_data, which writes it to the directory the
				// helper ran in. That is submitHome in either container, so
				// fetch it on the access point, which has the tools.
				mustCompose(ctx, t, nil, "exec", "-T", "-u", submitUser, "-w", submitHome, "condor", "condor_transfer_data", cluster)
				stdoutPath = submitHome + "/copy-" + cluster + ".0.out"
			} else {
				// Organized output puts the job's log, stdout and stderr in
				// out/<cluster>/<job id>/, and nothing else: the object and
				// its checksum went to the origin.
				jobDir := submitHome + "/out/" + cluster + "/" + cluster + ".0"
				files := strings.Fields(mustCompose(ctx, t, nil, "exec", "-T", "condor", "ls", jobDir))
				if got := strings.Join(files, " "); got != "copy.err copy.log copy.out" {
					t.Errorf("files in %s = %q; want copy.err copy.log copy.out", jobDir, got)
				}
				stdoutPath = jobDir + "/copy.out"
			}
			wantStdout := hex.EncodeToString(sum[:]) + "  transfer.dat\n"
			if got := mustCompose(ctx, t, nil, "exec", "-T", "condor", "cat", stdoutPath); got != wantStdout {
				t.Errorf("job stdout (%s) = %q; want %q", stdoutPath, got, wantStdout)
			}
		})
	}
}

// runHelper runs pelican-copy-helper with args through the docker compose
// exec arguments execArgs (ending with the service), approving every device
// code it asks for, and returns the submitted cluster ID.
func runHelper(ctx context.Context, t *testing.T, webURL string, execArgs, args []string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	cmdArgs := []string{"exec", "-T",
		// Without a terminal, the Pelican client refuses to start a device flow.
		"-e", "PELICAN_SKIP_TERMINAL_CHECK=1"}
	cmdArgs = append(append(append(cmdArgs, execArgs...), "pelican-copy-helper"), args...)
	cmd := composeCmd(ctx, cmdArgs...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	approver := newApprover(webURL)
	scanned := make(chan struct{})
	go func() {
		defer close(scanned)
		seen := map[string]bool{}
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			line := scanner.Text()
			t.Logf("helper: %s", line)
			m := userCodeRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			code := m[1] + m[2]
			if seen[code] {
				continue
			}
			seen[code] = true
			if err := approver.approve(ctx, code); err != nil {
				t.Errorf("approving device code %s: %v", code, err)
				continue
			}
			t.Logf("Approved device code %s", code)
		}
	}()
	<-scanned // stderr must be drained before Wait
	err = cmd.Wait()
	t.Logf("helper stdout: %s", strings.TrimSpace(stdout.String()))
	if err != nil {
		t.Fatalf("pelican-copy-helper failed: %v", err)
	}
	m := clusterRe.FindStringSubmatch(stdout.String())
	if m == nil {
		t.Fatalf("no cluster ID in helper output %q", stdout.String())
	}
	return m[1]
}

// waitForJob waits for the job to complete and checks that it succeeded. A
// spooled job stays in the queue once completed (until its output is fetched
// or LeaveJobInQueue expires), so completion is JobStatus 4 in the queue, or
// the job's absence from it.
func waitForJob(ctx context.Context, t *testing.T, cluster string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Minute)
	for {
		q := mustCompose(ctx, t, nil, "exec", "-T", "-u", submitUser, "condor", "condor_q", cluster, "-af", "JobStatus", "ExitCode", "HoldReasonCode", "HoldReason")
		switch fields := strings.Fields(q); {
		case len(fields) >= 2 && fields[0] == "4":
			if fields[1] != "0" {
				t.Fatalf("job %s completed with exit code %s", cluster, fields[1])
			}
			t.Logf("Job %s completed", cluster)
			return
		case len(fields) == 0:
			// Left the queue.
			h := strings.Fields(mustCompose(ctx, t, nil, "exec", "-T", "-u", submitUser, "condor",
				"condor_history", cluster, "-limit", "1", "-af", "JobStatus", "ExitCode"))
			if len(h) != 2 || h[0] != "4" || h[1] != "0" {
				t.Fatalf("job %s did not complete successfully: JobStatus, ExitCode = %q", cluster, h)
			}
			t.Logf("Job %s completed", cluster)
			return
		case fields[0] == "5" && (len(fields) < 3 || fields[2] != "16"):
			// Hold code 16 is SpoolingInput: the schedd releases it once the
			// helper's spool of the job's files has been processed.
			t.Fatalf("job %s held: %s", cluster, strings.Join(fields[3:], " "))
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for job %s (condor_q: %s)", cluster, strings.TrimSpace(q))
		}
		time.Sleep(2 * time.Second)
	}
}

// approver plays the user in the device-code flow: it logs in to the origin's
// web API and approves user codes at the /data namespace's issuer.
type approver struct {
	base   string
	client *http.Client
	logged bool
}

func newApprover(base string) *approver {
	jar, _ := cookiejar.New(nil) // never fails with nil options
	return &approver{
		base: base,
		client: &http.Client{
			Jar:     jar,
			Timeout: 30 * time.Second,
			// The federation's certificate is self-signed.
			Transport:     &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (a *approver) approve(ctx context.Context, userCode string) error {
	if !a.logged {
		form := url.Values{"user": {issuerUser}, "password": {issuerPassword}}
		if _, err := a.do(ctx, http.MethodPost, "/api/v1.0/auth/login", "application/x-www-form-urlencoded", form.Encode()); err != nil {
			return fmt.Errorf("login: %w", err)
		}
		a.logged = true
	}

	devicePath := "/api/v1.0/issuer/ns/data/device"
	body, err := a.do(ctx, http.MethodGet, devicePath+"?user_code="+url.QueryEscape(userCode), "", "")
	if err != nil {
		return err
	}
	var page struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(body, &page); err != nil || page.CSRFToken == "" {
		return fmt.Errorf("no CSRF token in device page %q", body)
	}

	req, _ := json.Marshal(map[string]string{"user_code": userCode, "action": "approve", "csrf_token": page.CSRFToken})
	body, err = a.do(ctx, http.MethodPost, devicePath, "application/json", string(req))
	if err != nil {
		return err
	}
	var resp struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || resp.Status != "approved" {
		return fmt.Errorf("unexpected approval response %q", body)
	}
	return nil
}

func (a *approver) do(ctx context.Context, method, path, contentType, body string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, b)
	}
	return b, nil
}

func composeCmd(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "docker", append([]string{"compose", "-f", "compose.yaml"}, args...)...)
}

// compose runs a docker compose command and returns its stdout.
func compose(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
	cmd := composeCmd(ctx, args...)
	cmd.Stdin = stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("docker compose %s: %w\n%s%s", strings.Join(args, " "), err, stdout.String(), stderr.String())
	}
	return stdout.String(), nil
}

func mustCompose(ctx context.Context, t *testing.T, stdin io.Reader, args ...string) string {
	t.Helper()
	out, err := compose(ctx, stdin, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// dumpDiagnostics logs what is needed to debug a failed run.
func dumpDiagnostics(ctx context.Context, t *testing.T) {
	for _, args := range [][]string{
		{"ps", "-a"},
		{"logs", "--no-color", "--tail", "200", "pelican"},
		{"exec", "-T", "condor", "sh", "-c", "condor_q -all -long; condor_history -limit 5 -long"},
		{"exec", "-T", "condor", "sh", "-c", "tail -n 50 " + submitHome + "/out/*/*/copy.* " + spoolDir + "/*/*/*/copy-*; ls -la " + credDir},
		{"exec", "-T", "condor", "sh", "-c", "cd /var/log/condor && tail -n 100 CredLog ShadowLog StarterLog.slot1* SchedLog"},
	} {
		out, err := compose(ctx, nil, args...)
		if err != nil {
			t.Logf("diagnostics: %v", err)
			continue
		}
		t.Logf("docker compose %s:\n%s", strings.Join(args, " "), out)
	}
}
