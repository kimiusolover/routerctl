package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runCLIForTest(args ...string) (string, string, error) {
	var stdout, stderr bytes.Buffer
	err := RunWithIO(args, BuildInfo{Version: "1.2.3", Commit: "abc1234", Date: "2026-12-13"}, strings.NewReader(""), &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(gitArgs ...string) {
		t.Helper()
		cmd := exec.Command("git", gitArgs...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test Author",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test Author",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", gitArgs, err, string(out))
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "docs: initial commit")
	return dir
}

func TestRuleBGlobalHelpAndVersion(t *testing.T) {
	out, _, err := runCLIForTest("-v")
	if err != nil {
		t.Fatalf("-v failed: %v", err)
	}
	var ver BuildInfo
	if err := json.Unmarshal([]byte(out), &ver); err != nil {
		t.Fatalf("-v output is not valid JSON: %v\n%s", err, out)
	}
	if ver.Version != "1.2.3" || ver.Commit != "abc1234" || ver.Date != "2026-12-13" {
		t.Fatalf("unexpected version JSON: %+v", ver)
	}

	out, _, err = runCLIForTest("-h")
	if err != nil {
		t.Fatalf("-h failed: %v", err)
	}
	for _, want := range []string{"-I, --inspect", "-P, --plan", "-B, --build", "-S, --resolve", "-V, --verify", "-G, --git", "-R, --regulatory", "-T, --target", "-W, --workspace"} {
		if !strings.Contains(out, want) {
			t.Fatalf("root help missing %q:\n%s", want, out)
		}
	}

	for _, args := range [][]string{
		{"-B", "-h"},
		{"-V", "-h"},
		{"-Vc", "-h"},
		{"-G", "-h"},
		{"-Gc", "-h"},
		{"-R", "-h"},
		{"-Rx", "-h"},
	} {
		helpOut, _, helpErr := runCLIForTest(args...)
		if helpErr != nil {
			t.Fatalf("%v returned error: %v", args, helpErr)
		}
		if !strings.Contains(helpOut, "Usage:") {
			t.Fatalf("%v did not print Usage:\n%s", args, helpOut)
		}
	}
}

func TestRuleBManifestOperationsOrderIndependentAndBundled(t *testing.T) {
	manifestPath := filepath.Join("..", "..", "examples", "ax23v", "device.yaml")

	cases := [][]string{
		{"-I", "-f", manifestPath},
		{"-f", manifestPath, "-I"},
		{"-If", manifestPath},
		{"--inspect", "--file=" + manifestPath},
		{"-I", manifestPath},
	}
	for _, args := range cases {
		out, _, err := runCLIForTest(args...)
		if err != nil {
			t.Fatalf("%v failed: %v", args, err)
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("%v output is not valid JSON: %v\n%s", args, err, out)
		}
		if !strings.Contains(out, `"ax23v-lab"`) {
			t.Fatalf("%v output missing manifest name:\n%s", args, out)
		}
	}

	// Output format is unified to JSON; legacy -o/--format must be rejected.
	if _, _, err := runCLIForTest("-I", "-f", manifestPath, "-o", "yaml"); err == nil {
		t.Fatal("expected error for removed -o format flag")
	}

	// Plan (bundled and reversed) outputs JSON
	for _, args := range [][]string{
		{"-Pf", manifestPath},
		{"-f", manifestPath, "-P"},
	} {
		out, _, err := runCLIForTest(args...)
		if err != nil {
			t.Fatalf("%v failed: %v", args, err)
		}
		var plan map[string]any
		if err := json.Unmarshal([]byte(out), &plan); err != nil {
			t.Fatalf("%v output is not valid JSON: %v\n%s", args, err, out)
		}
	}

	// Verify (bundled, reversed, and legacy) outputs JSON
	for _, args := range [][]string{
		{"-Vf", manifestPath},
		{"-f", manifestPath, "-V"},
		{"verify", manifestPath},
	} {
		out, _, err := runCLIForTest(args...)
		if err != nil {
			t.Fatalf("%v failed: %v", args, err)
		}
		var res struct {
			OK       bool   `json:"ok"`
			Manifest string `json:"manifest"`
		}
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("%v output is not valid JSON: %v\n%s", args, err, out)
		}
		if !res.OK || res.Manifest != manifestPath {
			t.Fatalf("%v unexpected verify JSON: %+v", args, res)
		}
	}

	// Target (-T) and Workspace (-W) output JSON
	targetOut, _, err := runCLIForTest("-T")
	if err != nil {
		t.Fatalf("-T failed: %v", err)
	}
	var targetRes struct {
		Targets []manifestCandidate `json:"targets"`
	}
	if err := json.Unmarshal([]byte(targetOut), &targetRes); err != nil {
		t.Fatalf("-T output is not valid JSON: %v\n%s", err, targetOut)
	}
	if targetRes.Targets == nil {
		t.Fatalf("-T targets array should be non-nil JSON array: %s", targetOut)
	}

	wsOut, _, err := runCLIForTest("-W")
	if err != nil {
		t.Fatalf("-W failed: %v", err)
	}
	var wsRes struct {
		Root       string              `json:"root"`
		Candidates []manifestCandidate `json:"candidates"`
		Next       []string            `json:"next"`
	}
	if err := json.Unmarshal([]byte(wsOut), &wsRes); err != nil {
		t.Fatalf("-W output is not valid JSON: %v\n%s", err, wsOut)
	}
	if wsRes.Root == "" || len(wsRes.Next) == 0 {
		t.Fatalf("-W unexpected JSON: %+v", wsRes)
	}

	// Ambiguous -f + positional must be rejected
	if _, _, err := runCLIForTest("-V", "-f", manifestPath, manifestPath); err == nil {
		t.Fatal("expected error when both -f and positional manifest are specified")
	}
}

func TestRuleBExclusiveOperationsAndSubmodes(t *testing.T) {
	manifestPath := filepath.Join("..", "..", "examples", "ax23v", "device.yaml")

	errorCases := [][]string{
		{"-B", "-P", "-f", manifestPath},
		{"--build", "--plan", "-f", manifestPath},
		{"-G", "-s", "-c"},
		{"-R", "-m", "-v"},
		{"-V", "-c", "-l"},
		{"-Z"},
		{"-f", manifestPath},
		{"-G"},
		{"-R"},
	}
	for _, args := range errorCases {
		if _, _, err := runCLIForTest(args...); err == nil {
			t.Fatalf("expected error for %v, got nil", args)
		}
	}
}

func TestRuleBGitOperationsAndValueEdgeCases(t *testing.T) {
	repo := initTestGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "docs.md"), []byte("change\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// -Gs returns JSON status
	out, _, err := runCLIForTest("-Gs", "-r", repo)
	if err != nil {
		t.Fatalf("-Gs failed: %v", err)
	}
	var status struct {
		Branch  string   `json:"branch"`
		Changes []string `json:"changes"`
	}
	if err := json.Unmarshal([]byte(out), &status); err != nil {
		t.Fatalf("-Gs invalid JSON: %v\n%s", err, out)
	}
	if status.Branch != "main" || len(status.Changes) == 0 {
		t.Fatalf("unexpected status: %+v", status)
	}

	// -Gs must reject commit-only trailer flags (fixes legacy shared FlagSet bug)
	if _, _, err := runCLIForTest("-Gs", "-r", repo, "--reviewed-by", "Alice"); err == nil {
		t.Fatal("expected -Gs to reject --reviewed-by")
	}

	// Repeatable -a / --ai-assisted-by + reversed bundled -Gnc
	out, _, err = runCLIForTest("-Gnc", "-r", repo, "-a", "Grok", "-a", "OpenAI ChatGPT", "-w", "Yuta Nakano")
	if err != nil {
		t.Fatalf("-Gnc with multiple -a failed: %v", err)
	}
	var commitRes struct {
		Clean   bool   `json:"clean"`
		DryRun  bool   `json:"dry_run"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(out), &commitRes); err != nil {
		t.Fatalf("-Gnc invalid JSON: %v\n%s", err, out)
	}
	if commitRes.Clean || !commitRes.DryRun {
		t.Fatalf("unexpected -Gnc result: %+v", commitRes)
	}
	for _, want := range []string{"AI-Assisted-By: Grok", "AI-Assisted-By: OpenAI ChatGPT", "Reviewed-By: Yuta Nakano"} {
		if !strings.Contains(commitRes.Message, want) {
			t.Fatalf("dry-run commit message missing %q:\n%s", want, commitRes.Message)
		}
	}

	// Value-taking option values containing uppercase / submode-like strings must NOT be misparsed
	for _, msg := range []string{"-B", "-s", "Fix"} {
		out, _, err = runCLIForTest("-Gc", "-n", "-r", repo, "-m", msg)
		if err != nil {
			t.Fatalf("-Gc -m %q failed: %v", msg, err)
		}
		var res struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("-Gc -m %q invalid JSON: %v\n%s", msg, err, out)
		}
		if res.Message != msg {
			t.Fatalf("got message %q, want %q", res.Message, msg)
		}
	}

	// Attached short option value starting with lowercase (-mFix) must NOT trigger uppercase op
	out, _, err = runCLIForTest("-Gc", "-n", "-r", repo, "-mFix")
	if err != nil {
		t.Fatalf("-Gc -mFix failed: %v", err)
	}
	var attachedRes struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(out), &attachedRes); err != nil {
		t.Fatalf("-Gc -mFix invalid JSON: %v\n%s", err, out)
	}
	if attachedRes.Message != "Fix" {
		t.Fatalf("got message %q, want %q", attachedRes.Message, "Fix")
	}
}

func TestRuleBVerifyCommitAndLegacyCIContract(t *testing.T) {
	repo := initTestGitRepo(t)

	// Exact CI command contract used across 7 repositories
	for _, args := range [][]string{
		{"verify", "commit", "--repo", repo, "--profile", "policy-source", "HEAD"},
		// Interspersed flags after positional revision (now works with pflag!)
		{"verify", "commit", "HEAD", "--repo", repo, "--profile", "policy-source"},
		// Rule B forms
		{"-Vc", "-r", repo, "-p", "policy-source", "HEAD"},
		{"-r", repo, "-p", "policy-source", "HEAD", "-Vc"},
	} {
		out, _, err := runCLIForTest(args...)
		if err != nil {
			t.Fatalf("%v failed: %v", args, err)
		}
		var res struct {
			OK             bool     `json:"ok"`
			Repo           string   `json:"repo"`
			Revision       string   `json:"revision"`
			Profile        string   `json:"profile"`
			ReviewRequired bool     `json:"review_required"`
			Warnings       []string `json:"warnings"`
		}
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("%v invalid JSON: %v\n%s", args, err, out)
		}
		if !res.OK || res.Repo != repo || res.Revision != "HEAD" || res.Profile != "policy-source" || res.Warnings == nil {
			t.Fatalf("%v unexpected JSON: %+v", args, res)
		}
	}
}

func TestRuleBVerifyReleaseFlagsAndLegacyPositional(t *testing.T) {
	dir := t.TempDir()
	content := []byte("router-image-bytes")
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])

	manifestPath := filepath.Join(dir, "manifest.json")
	sumsPath := filepath.Join(dir, "SHA256SUMS")
	provPath := filepath.Join(dir, "provenance.json")

	manifestJSON := `{"artifacts":[{"name":"ax23v-v1.bin","sha256":"` + digest + `"}]}`
	sumsText := digest + "  ax23v-v1.bin\n"
	provJSON := `{"_type":"https://in-toto.io/Statement/v1","subject":[{"name":"ax23v-v1.bin","digest":{"sha256":"` + digest + `"}}]}`

	if err := os.WriteFile(manifestPath, []byte(manifestJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sumsPath, []byte(sumsText), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(provPath, []byte(provJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"-Vl", "-m", manifestPath, "-s", sumsPath, "-p", provPath},
		{"-m", manifestPath, "-s", sumsPath, "-p", provPath, "-Vl"},
		{"verify-release", manifestPath, sumsPath, provPath},
		{"release", "verify", manifestPath, sumsPath, provPath},
	} {
		out, _, err := runCLIForTest(args...)
		if err != nil {
			t.Fatalf("%v failed: %v", args, err)
		}
		var res struct {
			OK         bool   `json:"ok"`
			Manifest   string `json:"manifest"`
			Checksums  string `json:"checksums"`
			Provenance string `json:"provenance"`
		}
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("%v invalid JSON: %v\n%s", args, err, out)
		}
		if !res.OK || res.Manifest != manifestPath || res.Checksums != sumsPath || res.Provenance != provPath {
			t.Fatalf("%v unexpected JSON: %+v", args, res)
		}
	}

	// Mixing flags and positional args must fail
	if _, _, err := runCLIForTest("-Vl", "-m", manifestPath, sumsPath, provPath); err == nil {
		t.Fatal("expected error when mixing -m and positional args")
	}
}

func TestRuleBRegulatoryOperations(t *testing.T) {
	regDir := filepath.Join("..", "..", "examples", "ax23v", "regulatory", "JP")
	micReport := filepath.Join(regDir, "mic-report.txt")
	numSource := filepath.Join(regDir, "number-source-201-230283.txt")
	bundleYAML := filepath.Join(regDir, "evidence-bundle.yaml")
	profileYAML := filepath.Join(regDir, "certification-profile.yaml")

	// Import MIC document
	out, _, err := runCLIForTest("-Rm", "-f", micReport)
	if err != nil {
		t.Fatalf("-Rm -f failed: %v", err)
	}
	var imported map[string]any
	if err := json.Unmarshal([]byte(out), &imported); err != nil {
		t.Fatalf("-Rm invalid JSON: %v\n%s", err, out)
	}
	if !strings.Contains(out, `"authority": "MIC"`) {
		t.Fatalf("unexpected import output:\n%s", out)
	}

	// Import MIC from bundle (Rule B and legacy)
	for _, args := range [][]string{
		{"-Rm", "--bundle", bundleYAML},
		{"regulatory", "import", "mic", "--bundle", bundleYAML},
		{"regulatory", "import", "mic", "--bundle=" + bundleYAML},
	} {
		bOut, _, bErr := runCLIForTest(args...)
		if bErr != nil {
			t.Fatalf("%v failed: %v", args, bErr)
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(bOut), &doc); err != nil {
			t.Fatalf("%v invalid JSON: %v\n%s", args, err, bOut)
		}
		if !strings.Contains(bOut, `"201-230283"`) {
			t.Fatalf("%v output missing cert number:\n%s", args, bOut)
		}
	}

	// Validate & Derive & Explain pipeline
	tmpDir := t.TempDir()
	recordPath := filepath.Join(tmpDir, "record.json")
	if err := os.WriteFile(recordPath, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	valOut, _, err := runCLIForTest("-Rv", "-f", recordPath)
	if err != nil {
		t.Fatalf("-Rv failed: %v", err)
	}
	var valRes struct {
		OK     bool   `json:"ok"`
		Record string `json:"record"`
	}
	if err := json.Unmarshal([]byte(valOut), &valRes); err != nil || !valRes.OK || valRes.Record != recordPath {
		t.Fatalf("-Rv unexpected JSON: out=%q err=%v", valOut, err)
	}

	// Synthetic fixture has no certified_max observation, so -Rd must fail closed.
	if _, _, err := runCLIForTest("-Rd", "-f", recordPath); err == nil || !strings.Contains(err.Error(), "refusing to infer") {
		t.Fatalf("expected fail-closed derive error on synthetic record, got: %v", err)
	}

	// Explicit certified_max record should derive and explain cleanly.
	certifiedRecord := `{
  "apiVersion": "routerctl.regulatory/v1",
  "kind": "CertificationRecord",
  "jurisdiction": "JP",
  "device": {"vendor": "TP-Link", "model": "Archer AX23V", "revision": "v1"},
  "certification": {
    "authority": "MIC",
    "number": "201-test",
    "numberSource": {"type": "official_search", "matchStatus": "confirmed"},
    "source": {"document": "report.pdf", "sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
  },
  "radios": [{
    "band": "5GHz",
    "frequency": {"minMHz": 5180, "maxMHz": 5240},
    "txPower": {"value": 17, "unit": "dBm", "meaning": "certified_max"},
    "evidence": {"document": "report.pdf", "page": 23, "table": "RF Output Power"},
    "confidence": "verified"
  }]
}`
	certifiedPath := filepath.Join(tmpDir, "certified-record.json")
	if err := os.WriteFile(certifiedPath, []byte(certifiedRecord), 0o600); err != nil {
		t.Fatal(err)
	}
	derivedOut, _, err := runCLIForTest("-Rd", "-f", certifiedPath)
	if err != nil || !strings.Contains(derivedOut, `"wifi.5GHz.max_tx_power_dbm"`) {
		t.Fatalf("-Rd on certified_max failed: out=%q err=%v", derivedOut, err)
	}
	derivedPath := filepath.Join(tmpDir, "derived.json")
	if err := os.WriteFile(derivedPath, []byte(derivedOut), 0o600); err != nil {
		t.Fatal(err)
	}
	explainOut, _, err := runCLIForTest("-Re", "-f", derivedPath, "--key", "wifi.5GHz.max_tx_power_dbm")
	if err != nil {
		t.Fatalf("-Re failed: %v", err)
	}
	var explainRes struct {
		File        string `json:"file"`
		Key         string `json:"key"`
		Explanation string `json:"explanation"`
	}
	if err := json.Unmarshal([]byte(explainOut), &explainRes); err != nil {
		t.Fatalf("-Re invalid JSON: %v\n%s", err, explainOut)
	}
	if explainRes.Key != "wifi.5GHz.max_tx_power_dbm" || !strings.Contains(explainRes.Explanation, "17") {
		t.Fatalf("-Re unexpected JSON: %+v", explainRes)
	}

	// Profile check
	profOut, _, err := runCLIForTest("-Rp", "-f", profileYAML)
	if err != nil {
		t.Fatalf("-Rp failed: %v", err)
	}
	var profRes struct {
		Valid       bool   `json:"valid"`
		TXPermitted bool   `json:"tx_permitted"`
		Profile     string `json:"profile"`
		Message     string `json:"message"`
	}
	if err := json.Unmarshal([]byte(profOut), &profRes); err != nil {
		t.Fatalf("-Rp invalid JSON: %v\n%s", err, profOut)
	}
	if !profRes.Valid || profRes.TXPermitted || !strings.Contains(profRes.Message, "VALID: TX DENIED") {
		t.Fatalf("unexpected profile JSON: %+v", profRes)
	}

	// Bundle create with --key=value syntax (previously broken by len(args)==22)
	bundleOut, _, err := runCLIForTest(
		"-Rb",
		"--authority=MIC",
		"--number=201-230283",
		"--source-url=https://www.tele.soumu.go.jp/giteki/SearchServlet?pageID=jk01",
		"--checked-at=2026-09-01T00:00:00Z",
		"--checked-by=Yuta Nakano",
		"--number-evidence="+numSource,
		"--report="+micReport,
		"--vendor=TP-Link",
		"--model=Archer AX23V",
		"--revision=v1",
	)
	if err != nil {
		t.Fatalf("-Rb with --k=v failed: %v", err)
	}
	var bundleDoc map[string]any
	if err := json.Unmarshal([]byte(bundleOut), &bundleDoc); err != nil {
		t.Fatalf("-Rb invalid JSON: %v\n%s", err, bundleOut)
	}
	if !strings.Contains(bundleOut, `"certificationNumber": "201-230283"`) {
		t.Fatalf("unexpected bundle create output:\n%s", bundleOut)
	}

	// Label extract: --ocr and --no-ocr conflict check, and -i before -x does not collide with -m
	if _, _, err := runCLIForTest("-R", "-i", micReport, "-l", profileYAML, "-o", tmpDir, "-x", "--ocr", "--no-ocr"); err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("expected --ocr/--no-ocr conflict error, got: %v", err)
	}
}

func TestREPLStatelessFlagsAndConfirmGate(t *testing.T) {
	repo := initTestGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "note.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1) -Gcn (dry-run) must NOT prompt for confirmation.
	// 2) `repo commit` (legacy alias) MUST prompt for confirmation and must NOT inherit dry-run=true.
	input := strings.Join([]string{
		"-Gcn -r " + repo,
		"repo commit -r " + repo,
		"n",
		"quit",
	}, "\n") + "\n"

	var output bytes.Buffer
	if err := runInteractive(strings.NewReader(input), &output, BuildInfo{}); err != nil {
		t.Fatalf("runInteractive failed: %v", err)
	}
	text := output.String()
	if count := strings.Count(text, "Proceed with Git changes? [y/N]"); count != 1 {
		t.Fatalf("expected exactly 1 confirmation prompt (for repo commit, not -Gcn), got %d:\n%s", count, text)
	}

	// Verify Rule B completion candidates
	gitModes := completionCandidates([]string{"-G"}, true)
	if !strings.Contains(strings.Join(gitModes, ","), "-c") || !strings.Contains(strings.Join(gitModes, ","), "--sync") {
		t.Fatalf("unexpected -G completion candidates: %v", gitModes)
	}
	gitCommitFlags := completionCandidates([]string{"-Gc"}, true)
	if !strings.Contains(strings.Join(gitCommitFlags, ","), "--dry-run") || !strings.Contains(strings.Join(gitCommitFlags, ","), "-m") {
		t.Fatalf("unexpected -Gc completion candidates: %v", gitCommitFlags)
	}
}
