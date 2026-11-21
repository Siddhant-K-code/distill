package decisionmemory

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Siddhant-K-code/distill/internal/artifact"
	"github.com/Siddhant-K-code/distill/pkg/lock"
)

func TestDecisionMemoryLockCLI(t *testing.T) {
	bin := os.Getenv("DISTILL_DEMO_BINARY")
	if bin == "" {
		t.Skip("set DISTILL_DEMO_BINARY to the absolute path of a locally built distill")
	}
	if !filepath.IsAbs(bin) {
		t.Fatal("DISTILL_DEMO_BINARY must be absolute")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, records, _, _ := fixturePrototype(t)
	if generated := os.Getenv("DISTILL_DEMO_PHASE_A_PACKET"); generated != "" {
		if !filepath.IsAbs(generated) {
			t.Fatal("DISTILL_DEMO_PHASE_A_PACKET must be an absolute path to a trusted immutable fixture directory")
		}
		records[1].ApprovalRef = generatedReviewRef
		records[1].SyntheticPacket = SyntheticPacketRef{
			SHA256:        generatedPacketPin,
			SourceLocator: "intent#/criteria/0",
		}
		p.EvidenceFixtures[records[1].SyntheticPacket] = localEvidenceFixture(generated)
		t.Logf("using independently pinned generated packet %s", records[1].SyntheticPacket.SHA256)
	}
	policy := p.CurrentPermission
	revoked := false
	p.CurrentPermission = func(principal string, scope Scope, action Action) (bool, error) {
		if revoked && action == ExportContext {
			return false, nil
		}
		return policy(principal, scope, action)
	}

	var cliOutput bytes.Buffer
	var launches int
	run := func(args ...string) string {
		t.Helper()
		launches++
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = root
		cmd.Env = []string{"HOME=" + root}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("distill %s: %v\n%s", args[0], err, out)
		}
		cliOutput.Write(out)
		t.Log(strings.TrimSpace(string(out)))
		return string(out)
	}

	config := lock.Config{
		SchemaVersion:   lock.ConfigSchemaVersion,
		SourceRoot:      "sources",
		Sources:         []string{"decision.json"},
		Exclude:         []string{},
		ChunkBytes:      4096,
		TokenBudget:     4096,
		MetadataRemoval: "none",
	}
	want := canonical(t, records[1])
	export := func(dir string) error {
		return p.Deliver(reader, greetingScope, 2, ExportContext, func(selected []byte) error {
			if !bytes.Equal(selected, want) {
				return fmt.Errorf("only the selected synthetic replacement may enter Lock")
			}
			if err := os.Mkdir(dir, 0o700); err != nil {
				return err
			}
			sourceRoot := filepath.Join(dir, config.SourceRoot)
			if err := os.Mkdir(sourceRoot, 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(sourceRoot, config.Sources[0]), selected, 0o600); err != nil {
				return err
			}
			cfg := filepath.Join(dir, "config.json")
			if err := os.WriteFile(cfg, canonical(t, config), 0o600); err != nil {
				return err
			}
			lockPath := filepath.Join(dir, lock.LockFileName)
			locked := run("lock", cfg, "--output", lockPath)
			digest := ""
			for _, field := range strings.Fields(locked) {
				if sha, ok := strings.CutPrefix(field, "lock_sha256="); ok {
					digest = sha
				}
			}
			if !artifact.ValidDigest(digest) {
				return fmt.Errorf("distill lock did not report a valid digest")
			}
			built := filepath.Join(dir, "built")
			run("build", lockPath, "--output", built)
			run("verify", built, "--expected-lock-sha256", digest)
			return nil
		})
	}

	allowedDir := filepath.Join(root, "allowed")
	if err := export(allowedDir); err != nil {
		t.Fatal(err)
	}
	var locked lock.LockFile
	if err := artifact.DecodeCanonicalJSON(readDemoFile(t, allowedDir, lock.LockFileName), &locked); err != nil {
		t.Fatal(err)
	}
	if len(locked.Sources) != 1 || locked.Sources[0].Path != config.Sources[0] ||
		!locked.Sources[0].Included || locked.Sources[0].OriginalSHA256 != artifact.DigestBytes(want) ||
		len(locked.Chunks) != 1 || !locked.Chunks[0].Selected || locked.Chunks[0].SHA256 != artifact.DigestBytes(want) {
		t.Fatalf("unexpected Lock inventory or selection: %v %v", locked.Sources, locked.Chunks)
	}
	builtDir := filepath.Join(allowedDir, "built")
	bundle := readDemoFile(t, builtDir, lock.BundleFileName)
	if !bytes.Contains(bundle, want) || bytes.Contains(bundle, []byte(records[0].Statement)) {
		t.Fatal("Lock bundle did not contain only the active decision bytes")
	}

	loadAttestation := p.PacketOrigins.LoadAttestation
	p.PacketOrigins.LoadAttestation = nil
	cliOutput.Reset()
	unadmittedDir := filepath.Join(root, "missing-origin")
	if err := export(unadmittedDir); err != ErrPacketOrigin {
		t.Fatalf("export without origin: got %v; want %v", err, ErrPacketOrigin)
	}
	if launches != 3 || cliOutput.Len() != 0 {
		t.Fatal("export without origin invoked Lock or emitted output")
	}
	if _, err := os.Stat(unadmittedDir); !os.IsNotExist(err) {
		t.Fatalf("export without origin created a staging path or could not check it: %v", err)
	}
	p.PacketOrigins.LoadAttestation = loadAttestation

	revoked = true
	p.LoadRecords = func(Scope) ([]Record, error) {
		t.Fatal("revoked export reached the catalog")
		return nil, nil
	}
	cliOutput.Reset()
	for _, dir := range []string{allowedDir, filepath.Join(root, "denied")} {
		if err := export(dir); err != ErrDenied {
			t.Fatalf("revoked export: got %v; want %v", err, ErrDenied)
		}
	}
	if launches != 3 || cliOutput.Len() != 0 {
		t.Fatal("revoked export invoked Lock or emitted output")
	}
	if _, err := os.Stat(filepath.Join(root, "denied")); !os.IsNotExist(err) {
		t.Fatalf("revoked export created a staging path or could not check it: %v", err)
	}
	if !bytes.Equal(bundle, readDemoFile(t, builtDir, lock.BundleFileName)) {
		t.Fatal("revocation should not modify the earlier authorized artifact")
	}
}

func readDemoFile(t *testing.T, dir, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}
