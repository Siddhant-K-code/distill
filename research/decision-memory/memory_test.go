package decisionmemory

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Siddhant-K-code/distill/internal/artifact"
)

const reader = "synthetic-reader"

var greetingScope = Scope{Repository: "synthetic-greetings", Decision: "greeting-text"}

func fixturePrototype(t *testing.T) (*Prototype, []Record, *approvalHarness, *originHarness) {
	t.Helper()
	var records []Record
	loadFixture(t, "records.json", &records)
	approvals, verifier := newApprovalHarness(t)
	origins, originVerifier := newOriginHarness(t)
	fixture := localEvidenceFixture(filepath.Join("testdata", "evidence"))
	return &Prototype{
		CurrentPermission: func(principal string, scope Scope, action Action) (bool, error) {
			return principal == reader && scope == greetingScope && (action == BuildContext || action == ExportContext), nil
		},
		LoadRecords:   func(Scope) ([]Record, error) { return records, nil },
		Approvals:     verifier,
		PacketOrigins: originVerifier,
		EvidenceFixtures: map[SyntheticPacketRef]EvidenceFixture{
			{SHA256: stubPacketPin, SourceLocator: "intent#/summary"}:    fixture,
			{SHA256: stubPacketPin, SourceLocator: "intent#/criteria/0"}: fixture,
		},
	}, records, approvals, origins
}

func loadFixture(t *testing.T, name string, dst any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := artifact.DecodeCanonicalJSON(data, dst); err != nil {
		t.Fatalf("decode fixture %s: %v", name, err)
	}
}

func canonical(t *testing.T, v any) []byte {
	t.Helper()
	data, err := artifact.CanonicalJSON(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestDecisionLifecycle(t *testing.T) {
	p, records, _, _ := fixturePrototype(t)
	first, replacement := records[0], records[1]
	// Reversing the catalog proves ordering isn't the source of precedence.
	records[0], records[1] = replacement, first
	for _, tc := range []struct {
		version uint64
		action  Action
		want    Record
	}{
		{1, BuildContext, first},
		{2, ExportContext, replacement},
		{9, ExportContext, replacement},
	} {
		var output bytes.Buffer
		err := p.Deliver(reader, greetingScope, tc.version, tc.action, func(data []byte) error {
			_, err := output.Write(data)
			return err
		})
		if err != nil || !bytes.Equal(output.Bytes(), canonical(t, tc.want)) {
			t.Fatalf("version %d, %s: want only %s, got %q (%v)", tc.version, tc.action, tc.want.ID, output.Bytes(), err)
		}
	}
}

func TestRecordRejections(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*testing.T, []Record, *approvalHarness)
		want error
	}{
		{"modified statement", func(_ *testing.T, rs []Record, _ *approvalHarness) { rs[1].Statement += " Edited." }, ErrUnapproved},
		{"changed packet", func(_ *testing.T, rs []Record, _ *approvalHarness) { rs[1].SyntheticPacket.SHA256 = generatedPacketPin }, ErrUnapproved},
		{"changed revision", func(_ *testing.T, rs []Record, _ *approvalHarness) { rs[1].ChangeRevision = "synthetic-other" }, ErrUnapproved},
		{"owner does not approve", func(_ *testing.T, rs []Record, a *approvalHarness) { delete(a.signed, rs[1].ApprovalRef) }, ErrUnapproved},
		{"borrowed approval", func(_ *testing.T, rs []Record, _ *approvalHarness) { rs[1].ApprovalRef = rs[0].ApprovalRef }, ErrUnapproved},
		{"invalid packet digest", func(_ *testing.T, rs []Record, _ *approvalHarness) { rs[1].SyntheticPacket.SHA256 = "not-a-digest" }, ErrInvalidRecord},
		{"foreign scope", func(_ *testing.T, rs []Record, _ *approvalHarness) { rs[1].Scope.Decision = "worker-limit" }, ErrInvalidRecord},
		{"duplicate id", func(_ *testing.T, rs []Record, _ *approvalHarness) { rs[1].ID = rs[0].ID }, ErrInvalidRecord},
		{"missing link", func(_ *testing.T, rs []Record, _ *approvalHarness) { rs[1].Supersedes = []string{"missing"} }, ErrInvalidRecord},
		{"duplicate link", func(_ *testing.T, rs []Record, _ *approvalHarness) { rs[1].Supersedes = []string{rs[0].ID, rs[0].ID} }, ErrInvalidRecord},
		{"cycle", func(_ *testing.T, rs []Record, _ *approvalHarness) { rs[0].Supersedes = []string{rs[1].ID} }, ErrInvalidRecord},
		{"same-version link", func(_ *testing.T, rs []Record, _ *approvalHarness) { rs[1].EffectiveVersion = rs[0].EffectiveVersion }, ErrInvalidRecord},
		{"approved active records conflict despite different versions", func(t *testing.T, rs []Record, a *approvalHarness) {
			rs[1].Supersedes = []string{}
			a.approveRecord(t, rs[1])
		}, ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, records, approvals, _ := fixturePrototype(t)
			tc.edit(t, records, approvals)
			requireNoDelivery(t, p, reader, greetingScope, ExportContext, tc.want)
		})
	}
}

func TestSignedApprovalBindsPacketAndRevisionSeparately(t *testing.T) {
	for _, field := range []string{"locator", "digest", "revision"} {
		t.Run(field, func(t *testing.T) {
			p, records, approvals, _ := fixturePrototype(t)
			ref := records[1].ApprovalRef
			stored := approvals.signed[ref].Statement
			// Keep the approved record digest valid but change its asserted provenance.
			switch field {
			case "locator":
				stored.Binding.Packet.SourceLocator = records[0].SyntheticPacket.SourceLocator
			case "digest":
				stored.Binding.Packet.SHA256 = generatedPacketPin
			case "revision":
				stored.Binding.ChangeRevision = "synthetic-other"
			}
			approvals.signed[ref] = approvals.reviewer.sign(t, stored)
			requireNoDelivery(t, p, reader, greetingScope, ExportContext, ErrUnapproved)
		})
	}
}

func TestPermissionDenyBeforeSelection(t *testing.T) {
	otherScope := Scope{Repository: greetingScope.Repository, Decision: "worker-limit"}
	for _, tc := range []struct {
		name      string
		principal string
		scope     Scope
		action    Action
		policy    func(*Prototype)
	}{
		{"missing policy", reader, greetingScope, BuildContext, func(p *Prototype) { p.CurrentPermission = nil }},
		{"ungranted principal", "other-reader", greetingScope, BuildContext, nil},
		{"ungranted decision in same repository", reader, otherScope, BuildContext, nil},
		{"unknown action", reader, greetingScope, "read-everything", nil},
		{"build-only grant cannot export", reader, greetingScope, ExportContext, func(p *Prototype) {
			p.CurrentPermission = func(_ string, _ Scope, action Action) (bool, error) { return action == BuildContext, nil }
		}},
		{"export grant with no build grant", reader, greetingScope, ExportContext, func(p *Prototype) {
			p.CurrentPermission = func(_ string, _ Scope, action Action) (bool, error) { return action == ExportContext, nil }
		}},
		{"policy error is not an allow", reader, greetingScope, BuildContext, func(p *Prototype) {
			p.CurrentPermission = func(string, Scope, Action) (bool, error) { return true, fmt.Errorf("simulated outage") }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _, _, _ := fixturePrototype(t)
			if tc.policy != nil {
				tc.policy(p)
			}
			p.LoadRecords = func(Scope) ([]Record, error) {
				t.Fatal("denied request reached the record loader")
				return nil, nil
			}
			p.Approvals.LoadApproval = func(string) (SignedApproval, error) {
				t.Fatal("denied request reached the signed approval loader")
				return SignedApproval{}, nil
			}
			p.PacketOrigins.LoadAttestation = func(string) (SignedPacketOrigin, error) {
				t.Fatal("denied request reached the packet origin loader")
				return SignedPacketOrigin{}, nil
			}
			for ref, fixture := range p.EvidenceFixtures {
				fixture.OpenPacket, fixture.OpenIntent = unexpectedOpen(t), unexpectedOpen(t)
				p.EvidenceFixtures[ref] = fixture
			}
			requireNoDelivery(t, p, tc.principal, tc.scope, tc.action, ErrDenied)
		})
	}
}

func TestRevocationDuringSelection(t *testing.T) {
	p, records, _, _ := fixturePrototype(t)
	exportAllowed := true
	p.CurrentPermission = func(_ string, _ Scope, action Action) (bool, error) {
		return action == BuildContext || exportAllowed, nil
	}
	p.LoadRecords = func(Scope) ([]Record, error) {
		exportAllowed = false
		return records, nil
	}
	live := p.EvidenceFixtures[records[1].SyntheticPacket]
	live.OpenPacket = unexpectedOpen(t)
	p.EvidenceFixtures[records[1].SyntheticPacket] = live
	requireNoDelivery(t, p, reader, greetingScope, ExportContext, ErrDenied)
	if exportAllowed {
		t.Fatal("the selection phase did not run")
	}
}

func requireNoDelivery(t *testing.T, p *Prototype, principal string, resource Scope, action Action, want error) error {
	t.Helper()
	err := p.Deliver(principal, resource, 2, action, func([]byte) error {
		t.Fatal("refused request reached the output sink")
		return nil
	})
	if !errors.Is(err, want) {
		t.Fatalf("got %v; want %v", err, want)
	}
	return err
}
