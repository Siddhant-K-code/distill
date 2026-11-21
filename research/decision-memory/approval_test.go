package decisionmemory

import (
	"crypto/ed25519"
	"errors"
	"testing"

	"github.com/Siddhant-K-code/distill/internal/artifact"
)

const (
	stubPacketPin      = "866bdc67ae11d7798d021418307a4a89ac1f10fb95e3ba8fea4808b7c26ae69c"
	generatedPacketPin = "92c1e896d9ab6b38831709867bdf87f8c5623fa432b73d8e95e0423039ec3019"
	generatedReviewRef = "simulated-generated-review-v2"
	fixtureRevision    = "synthetic-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

type demoSigner struct {
	id     string
	public ed25519.PublicKey
	key    ed25519.PrivateKey
}

func newDemoSigner(t *testing.T) demoSigner {
	t.Helper()
	public, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return demoSigner{id: artifact.DigestBytes(public), public: public, key: key}
}

func (r demoSigner) sign(t *testing.T, statement ApprovalStatement) SignedApproval {
	t.Helper()
	statement.ReviewerKeyID = r.id
	message, err := approvalMessage(statement)
	if err != nil {
		t.Fatal(err)
	}
	return SignedApproval{Statement: statement, Signature: ed25519.Sign(r.key, message)}
}

type approvalHarness struct {
	reviewer demoSigner
	signed   map[string]SignedApproval
}

func newApprovalHarness(t *testing.T) (*approvalHarness, ApprovalVerifier) {
	t.Helper()
	r := newDemoSigner(t)
	h := &approvalHarness{reviewer: r, signed: make(map[string]SignedApproval)}
	for _, entry := range []struct {
		ref, recordDigest, packetDigest, locator string
	}{
		{"simulated-review-v1", "2b67e13b98febd8927fd060d412178fa0d66b1997055532c25ab42d64b80b6f8", stubPacketPin, "intent#/summary"},
		{"simulated-review-v2", "118895ce53a3c6f3aa329eea381eb663e957921c751eb55f9ae8c34525d7c8d5", stubPacketPin, "intent#/criteria/0"},
		{generatedReviewRef, "db13b34b0026786d4e38cc5d9b6b4dacb4f9948dc90dbff6f11e16212c1ff403", generatedPacketPin, "intent#/criteria/0"},
	} {
		// Sign independent demo pins, never bytes returned by the proposal or packet loader.
		h.signed[entry.ref] = r.sign(t, ApprovalStatement{
			ApprovalRef: entry.ref, Scope: greetingScope,
			Binding: ApprovalBinding{
				RecordSHA256:   entry.recordDigest,
				Packet:         SyntheticPacketRef{SHA256: entry.packetDigest, SourceLocator: entry.locator},
				ChangeRevision: fixtureRevision,
			},
		})
	}
	return h, ApprovalVerifier{
		LoadApproval: func(ref string) (SignedApproval, error) {
			if signed, ok := h.signed[ref]; ok {
				return signed, nil
			}
			return SignedApproval{}, ErrUnapproved
		},
		TrustedKeys:      map[string]ed25519.PublicKey{r.id: r.public},
		AllowedReviewers: map[Scope]map[string]bool{greetingScope: {r.id: true}},
	}
}

// approveRecord is only for negative controls that inject a separately
// authorized test statement so a later validation stage can be exercised.
func (h *approvalHarness) approveRecord(t *testing.T, record Record) {
	t.Helper()
	h.signed[record.ApprovalRef] = h.reviewer.sign(t, ApprovalStatement{
		ApprovalRef: record.ApprovalRef, Scope: record.Scope, Binding: approvalBinding(record, canonical(t, record)),
	})
}

func TestSignedApprovalRejections(t *testing.T) {
	otherScope := Scope{Repository: greetingScope.Repository, Decision: "worker-limit"}
	for _, tc := range []struct {
		name string
		edit func(*testing.T, *ApprovalVerifier, *approvalHarness, SignedApproval) SignedApproval
	}{
		{"corrupted signature", func(_ *testing.T, _ *ApprovalVerifier, _ *approvalHarness, approval SignedApproval) SignedApproval {
			approval.Signature[0] ^= 1
			return approval
		}},
		{"missing signature", func(_ *testing.T, _ *ApprovalVerifier, _ *approvalHarness, approval SignedApproval) SignedApproval {
			approval.Signature = nil
			return approval
		}},
		{"unknown key despite scope entry", func(t *testing.T, v *ApprovalVerifier, _ *approvalHarness, approval SignedApproval) SignedApproval {
			unknown := newDemoSigner(t)
			v.AllowedReviewers[greetingScope][unknown.id] = true
			return unknown.sign(t, approval.Statement)
		}},
		{"trusted reviewer for a different decision", func(t *testing.T, v *ApprovalVerifier, _ *approvalHarness, approval SignedApproval) SignedApproval {
			other := newDemoSigner(t)
			v.TrustedKeys[other.id] = other.public
			v.AllowedReviewers[otherScope] = map[string]bool{other.id: true}
			return other.sign(t, approval.Statement)
		}},
		{"substituted key under a trusted fingerprint", func(t *testing.T, v *ApprovalVerifier, h *approvalHarness, approval SignedApproval) SignedApproval {
			other := newDemoSigner(t)
			v.TrustedKeys[h.reviewer.id] = other.public
			message, err := approvalMessage(approval.Statement)
			if err != nil {
				t.Fatal(err)
			}
			approval.Signature = ed25519.Sign(other.key, message)
			return approval
		}},
		{"different purpose or version", func(t *testing.T, _ *ApprovalVerifier, h *approvalHarness, approval SignedApproval) SignedApproval {
			otherDomain := append([]byte("decision-memory/demo-approval/v0\n"), canonical(t, approval.Statement)...)
			approval.Signature = ed25519.Sign(h.reviewer.key, otherDomain)
			return approval
		}},
		{"wrong signed approval reference", func(t *testing.T, _ *ApprovalVerifier, h *approvalHarness, approval SignedApproval) SignedApproval {
			approval.Statement.ApprovalRef = "other-approval"
			return h.reviewer.sign(t, approval.Statement)
		}},
		{"wrong signed scope", func(t *testing.T, _ *ApprovalVerifier, h *approvalHarness, approval SignedApproval) SignedApproval {
			approval.Statement.Scope = otherScope
			return h.reviewer.sign(t, approval.Statement)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, records, approvals, _ := fixturePrototype(t)
			// Verify the candidate directly to isolate this exact failure even
			// if the test changes the shared trust configuration.
			record := records[1]
			ref := record.ApprovalRef
			approvals.signed[ref] = tc.edit(t, &p.Approvals, approvals, approvals.signed[ref])
			_, err := p.Approvals.verify(ref, record.Scope, approvalBinding(record, canonical(t, record)))
			if !errors.Is(err, ErrUnapproved) {
				t.Fatalf("got %v; want %v", err, ErrUnapproved)
			}
			f := p.EvidenceFixtures[record.SyntheticPacket]
			f.OpenPacket = unexpectedOpen(t)
			p.EvidenceFixtures[record.SyntheticPacket] = f
			requireNoDelivery(t, p, reader, greetingScope, ExportContext, ErrUnapproved)
		})
	}
}
