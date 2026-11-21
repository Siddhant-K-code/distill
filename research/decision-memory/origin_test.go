package decisionmemory

import (
	"crypto/ed25519"
	"strings"
	"testing"
)

func demoTarget() EvidenceTarget {
	return EvidenceTarget{
		Repo: "demo/greetings", PR: 7, Task: "friendlier-label",
		Base: strings.Repeat("a", 40), Head: strings.Repeat("b", 40),
	}
}

type originHarness struct {
	producer demoSigner
	signed   map[string]SignedPacketOrigin
}

func newOriginHarness(t *testing.T) (*originHarness, PacketOriginVerifier) {
	t.Helper()
	producer := newDemoSigner(t)
	h := &originHarness{producer: producer, signed: make(map[string]SignedPacketOrigin)}
	target := demoTarget()
	for _, pin := range []string{stubPacketPin, generatedPacketPin} {
		h.pin(t, pin, target)
	}
	return h, PacketOriginVerifier{
		LoadAttestation: func(digest string) (SignedPacketOrigin, error) {
			if signed, ok := h.signed[digest]; ok {
				return signed, nil
			}
			return SignedPacketOrigin{}, ErrPacketOrigin
		},
		TrustedKeys:      map[string]ed25519.PublicKey{producer.id: producer.public},
		AllowedProducers: map[string]map[string]bool{target.Repo: {producer.id: true}},
	}
}

func (h *originHarness) pin(t *testing.T, digest string, target EvidenceTarget) {
	t.Helper()
	h.signed[digest] = h.producer.attest(t, PacketOriginStatement{PacketSHA256: digest, Target: target})
}

func (r demoSigner) attest(t *testing.T, statement PacketOriginStatement) SignedPacketOrigin {
	t.Helper()
	statement.ProducerKeyID = r.id
	message, err := signedStatementMessage(packetOriginDomain, statement)
	if err != nil {
		t.Fatal(err)
	}
	return SignedPacketOrigin{Statement: statement, Signature: ed25519.Sign(r.key, message)}
}

func preventEvidenceReads(t *testing.T, p *Prototype, ref SyntheticPacketRef) {
	t.Helper()
	fixture := p.EvidenceFixtures[ref]
	fixture.OpenPacket, fixture.OpenIntent = unexpectedOpen(t), unexpectedOpen(t)
	p.EvidenceFixtures[ref] = fixture
}

func TestPacketOriginRejectsBeforeEvidenceReads(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*testing.T, *Prototype, *approvalHarness, *originHarness)
	}{
		{"missing verifier", func(_ *testing.T, p *Prototype, _ *approvalHarness, _ *originHarness) {
			p.PacketOrigins = PacketOriginVerifier{}
		}},
		{"missing attestation", func(_ *testing.T, _ *Prototype, _ *approvalHarness, h *originHarness) {
			delete(h.signed, stubPacketPin)
		}},
		{"tampered signature", func(_ *testing.T, _ *Prototype, _ *approvalHarness, h *originHarness) {
			h.signed[stubPacketPin].Signature[0] ^= 1
		}},
		{"different signature domain", func(t *testing.T, _ *Prototype, _ *approvalHarness, h *originHarness) {
			signed := h.signed[stubPacketPin]
			message, err := signedStatementMessage(approvalDomain, signed.Statement)
			if err != nil {
				t.Fatal(err)
			}
			signed.Signature = ed25519.Sign(h.producer.key, message)
			h.signed[stubPacketPin] = signed
		}},
		{"signer's own key is not trusted", func(t *testing.T, p *Prototype, _ *approvalHarness, h *originHarness) {
			unknown := newDemoSigner(t)
			h.signed[stubPacketPin] = unknown.attest(t, h.signed[stubPacketPin].Statement)
			p.PacketOrigins.AllowedProducers[demoTarget().Repo][unknown.id] = true
		}},
		{"trusted key allowed in a different repository", func(_ *testing.T, p *Prototype, _ *approvalHarness, h *originHarness) {
			delete(p.PacketOrigins.AllowedProducers, demoTarget().Repo)
			p.PacketOrigins.AllowedProducers["demo/other"] = map[string]bool{h.producer.id: true}
		}},
		{"reviewer signs origin", func(t *testing.T, _ *Prototype, a *approvalHarness, h *originHarness) {
			h.signed[stubPacketPin] = a.reviewer.attest(t, h.signed[stubPacketPin].Statement)
		}},
		{"reviewer also registered as producer", func(t *testing.T, p *Prototype, a *approvalHarness, h *originHarness) {
			r := a.reviewer
			p.PacketOrigins.TrustedKeys[r.id] = r.public
			p.PacketOrigins.AllowedProducers[demoTarget().Repo][r.id] = true
			h.signed[stubPacketPin] = r.attest(t, h.signed[stubPacketPin].Statement)
		}},
		{"producer key material also registered as reviewer under an alias", func(_ *testing.T, p *Prototype, _ *approvalHarness, h *originHarness) {
			p.Approvals.TrustedKeys["aliased-key"] = h.producer.public
		}},
		{"valid signature for another packet", func(_ *testing.T, _ *Prototype, _ *approvalHarness, h *originHarness) {
			h.signed[stubPacketPin] = h.signed[generatedPacketPin]
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, records, approvals, origins := fixturePrototype(t)
			tc.edit(t, p, approvals, origins)
			preventEvidenceReads(t, p, records[1].SyntheticPacket)
			requireNoDelivery(t, p, reader, greetingScope, ExportContext, ErrPacketOrigin)
		})
	}
}

func TestPacketOriginBindsFullTarget(t *testing.T) {
	for _, tc := range []struct {
		field string
		edit  func(*EvidenceTarget)
	}{
		{"repo", func(target *EvidenceTarget) { target.Repo = "demo/other" }},
		{"pr", func(target *EvidenceTarget) { target.PR++ }},
		{"task", func(target *EvidenceTarget) { target.Task = "other-task" }},
		{"base", func(target *EvidenceTarget) { target.Base = strings.Repeat("c", 40) }},
		{"head", func(target *EvidenceTarget) { target.Head = strings.Repeat("c", 40) }},
	} {
		t.Run(tc.field, func(t *testing.T) {
			p, records, _, origins := fixturePrototype(t)
			target := demoTarget()
			tc.edit(&target)
			origins.pin(t, stubPacketPin, target)
			preventEvidenceReads(t, p, records[1].SyntheticPacket)
			requireNoDelivery(t, p, reader, greetingScope, ExportContext, ErrPacketOrigin)
		})
	}
}

func TestRevocationDuringOriginLoadStopsEvidenceReads(t *testing.T) {
	p, records, _, _ := fixturePrototype(t)
	preventEvidenceReads(t, p, records[1].SyntheticPacket)
	policy, load := p.CurrentPermission, p.PacketOrigins.LoadAttestation
	revoked := false
	p.CurrentPermission = func(principal string, scope Scope, action Action) (bool, error) {
		if revoked && action == ExportContext {
			return false, nil
		}
		return policy(principal, scope, action)
	}
	p.PacketOrigins.LoadAttestation = func(digest string) (SignedPacketOrigin, error) {
		revoked = true
		return load(digest)
	}
	requireNoDelivery(t, p, reader, greetingScope, ExportContext, ErrDenied)
	if !revoked {
		t.Fatal("attestation loader was not reached")
	}
}
