package decisionmemory

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Siddhant-K-code/distill/internal/artifact"
)

func localEvidenceFixture(dir string) EvidenceFixture {
	open := func(name string) func() (io.ReadCloser, error) {
		return func() (io.ReadCloser, error) {
			root, err := os.OpenRoot(dir)
			if err != nil {
				return nil, err
			}
			defer root.Close()
			info, err := root.Lstat(name)
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() {
				return nil, fmt.Errorf("fixture must be a regular file")
			}
			return root.Open(name)
		}
	}
	return EvidenceFixture{
		Scope:      greetingScope,
		Target:     demoTarget(),
		OpenPacket: open("packet.json"),
		OpenIntent: open("sources/intent.txt"),
	}
}

func unexpectedOpen(t *testing.T) func() (io.ReadCloser, error) {
	t.Helper()
	return func() (io.ReadCloser, error) {
		t.Fatal("rejected delivery opened evidence")
		return nil, nil
	}
}

func TestApprovedRecordStillNeedsEvidenceAdmission(t *testing.T) {
	p, records, _, _ := fixturePrototype(t)
	delete(p.EvidenceFixtures, records[1].SyntheticPacket)
	requireNoDelivery(t, p, reader, greetingScope, ExportContext, ErrEvidence)
}

func openBytes(data []byte) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }
}

func TestDecisionEvidenceRejections(t *testing.T) {
	packet, err := os.ReadFile(filepath.Join("testdata", "evidence", "packet.json"))
	if err != nil {
		t.Fatal(err)
	}
	intent, err := os.ReadFile(filepath.Join("testdata", "evidence", "sources", "intent.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		edit      func(*testing.T, *EvidenceFixture)
		admit     []byte
		locator   string
		wantCheck string
	}{
		{
			name: "unadmitted changed packet", wantCheck: "packet bytes or digest",
			edit: func(t *testing.T, f *EvidenceFixture) {
				f.OpenPacket = openBytes(bytes.ReplaceAll(packet, []byte("Greeting"), []byte("Edited")))
				f.OpenIntent = unexpectedOpen(t)
			},
		},
		{
			name: "changed retained source", wantCheck: "retained source bytes or digest",
			edit: func(_ *testing.T, f *EvidenceFixture) {
				f.OpenIntent = openBytes(bytes.ReplaceAll(intent, []byte("Hello"), []byte("Other")))
			},
		},
		{
			name: "wrong schema", admit: bytes.ReplaceAll(packet, []byte("packet/v0"), []byte("packet/v9")),
			wantCheck: "packet schema, integrity, or target",
		},
		{
			name: "wrong target", admit: bytes.ReplaceAll(packet, []byte(`"pr": 7`), []byte(`"pr": 8`)),
			wantCheck: "packet schema, integrity, or target",
		},
		{
			name: "ambiguous packet JSON", admit: bytes.ReplaceAll(packet, []byte(`"pr": 7`), []byte(`"pr": 9, "pr": 7`)),
			wantCheck: "packet schema, integrity, or target",
		},
		{
			name: "non-synthetic source", admit: bytes.ReplaceAll(packet, []byte("SYNTHETIC"), []byte("REVIEWED_NONSENSITIVE")),
			wantCheck: "source table entry",
		},
		{
			name: "wrong claimed pointer", admit: bytes.ReplaceAll(packet, []byte("/criteria/0"), []byte("/summary")),
			wantCheck: "packet locator",
		},
		{
			name: "traversal retained path", admit: bytes.ReplaceAll(packet, []byte("sources/intent.txt"), []byte("../intent.txt")),
			wantCheck: "source table entry",
		},
		{
			name: "unsupported pointer spelling", locator: "intent#/criteria/00",
			wantCheck: "fixture admission or locator",
			edit:      func(t *testing.T, f *EvidenceFixture) { f.OpenPacket = unexpectedOpen(t) },
		},
		{
			name: "missing source", locator: "missing#/criteria/0", wantCheck: "locator source is missing",
			edit: func(t *testing.T, f *EvidenceFixture) { f.OpenIntent = unexpectedOpen(t) },
		},
		{
			name: "oversize packet", wantCheck: "packet bytes or digest",
			edit: func(_ *testing.T, f *EvidenceFixture) {
				f.OpenPacket = openBytes(bytes.Repeat([]byte{' '}, packetLimit+1))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, records, approvals, origins := fixturePrototype(t)
			r := &records[1]
			f := p.EvidenceFixtures[r.SyntheticPacket]
			if tc.admit != nil {
				// Deliberately pin malformed bytes in this negative control to
				// exercise the checks that follow digest verification.
				f.OpenPacket = openBytes(tc.admit)
				f.OpenIntent = unexpectedOpen(t)
				pin := artifact.DigestBytes(tc.admit)
				origins.pin(t, pin, demoTarget())
				r.SyntheticPacket.SHA256 = pin
			}
			if tc.locator != "" {
				r.SyntheticPacket.SourceLocator = tc.locator
			}
			if tc.edit != nil {
				tc.edit(t, &f)
			}
			p.EvidenceFixtures[r.SyntheticPacket] = f
			approvals.approveRecord(t, *r)
			err := requireNoDelivery(t, p, reader, greetingScope, ExportContext, ErrEvidence)
			if want := evidenceError(tc.wantCheck).Error(); err.Error() != want {
				t.Fatalf("got %v; want %s", err, want)
			}
		})
	}
}

func TestRetainedPointerAfterHashMatch(t *testing.T) {
	dir := filepath.Join("testdata", "evidence")
	packet := readDemoFile(t, dir, "packet.json")
	intent := readDemoFile(t, dir, "sources/intent.txt")
	for _, tc := range []struct {
		name, old, replacement, check string
	}{
		{"wrong value", "Greeting is Hello.", "A different criterion.", "retained criterion pointer"},
		{"missing criterion", `"criteria": [`, `"unreferenced": [`, "retained criterion index"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wrongIntent := bytes.ReplaceAll(intent, []byte(tc.old), []byte(tc.replacement))
			wrongPacket := bytes.ReplaceAll(packet, []byte(artifact.DigestBytes(intent)), []byte(artifact.DigestBytes(wrongIntent)))
			p, records, approvals, origins := fixturePrototype(t)
			r := &records[1]
			f := p.EvidenceFixtures[r.SyntheticPacket]
			f.OpenPacket, f.OpenIntent = openBytes(wrongPacket), openBytes(wrongIntent)
			pin := artifact.DigestBytes(wrongPacket)
			origins.pin(t, pin, demoTarget())
			r.SyntheticPacket.SHA256 = pin
			p.EvidenceFixtures[r.SyntheticPacket] = f
			approvals.approveRecord(t, *r)
			err := requireNoDelivery(t, p, reader, greetingScope, ExportContext, ErrEvidence)
			if want := evidenceError(tc.check).Error(); err.Error() != want {
				t.Fatalf("got %v; want %s", err, want)
			}
		})
	}
}

func TestRevocationDuringEvidenceVerification(t *testing.T) {
	for _, phase := range []string{"packet", "retained source"} {
		t.Run(phase, func(t *testing.T) {
			p, records, _, _ := fixturePrototype(t)
			allowed := true
			policy := p.CurrentPermission
			p.CurrentPermission = func(principal string, scope Scope, action Action) (bool, error) {
				if !allowed {
					return false, nil
				}
				return policy(principal, scope, action)
			}
			ref := records[1].SyntheticPacket
			f := p.EvidenceFixtures[ref]
			revoke := func(open func() (io.ReadCloser, error)) func() (io.ReadCloser, error) {
				return func() (io.ReadCloser, error) {
					allowed = false
					return open()
				}
			}
			if phase == "packet" {
				f.OpenPacket, f.OpenIntent = revoke(f.OpenPacket), unexpectedOpen(t)
			} else {
				f.OpenIntent = revoke(f.OpenIntent)
			}
			p.EvidenceFixtures[ref] = f
			requireNoDelivery(t, p, reader, greetingScope, ExportContext, ErrDenied)
			if allowed {
				t.Fatalf("the %s was never opened", phase)
			}
		})
	}
}
