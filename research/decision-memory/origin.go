package decisionmemory

import (
	"crypto/ed25519"
	"errors"

	"github.com/Siddhant-K-code/distill/internal/artifact"
)

const packetOriginDomain = "decision-memory/demo-packet-origin/v1\n"

var ErrPacketOrigin = errors.New("missing or invalid packet origin attestation")

type PacketOriginStatement struct {
	PacketSHA256  string         `json:"packet_sha256"`
	Target        EvidenceTarget `json:"target"`
	ProducerKeyID string         `json:"producer_key_id"`
}

type SignedPacketOrigin struct {
	Statement PacketOriginStatement
	Signature []byte
}

// PacketOriginVerifier loads detached attestations separately from the packet.
// Trusted keys and exact repository allowances come from caller configuration.
type PacketOriginVerifier struct {
	LoadAttestation  func(packetSHA256 string) (SignedPacketOrigin, error)
	TrustedKeys      map[string]ed25519.PublicKey
	AllowedProducers map[string]map[string]bool
}

func (v PacketOriginVerifier) verify(digest string, target EvidenceTarget, reviewerKeys map[string]ed25519.PublicKey) error {
	if v.LoadAttestation == nil || !v.independentOf(reviewerKeys) {
		return ErrPacketOrigin
	}
	attestation, err := v.LoadAttestation(digest)
	s := attestation.Statement
	if err != nil || s.PacketSHA256 != digest || s.Target != target ||
		!v.AllowedProducers[target.Repo][s.ProducerKeyID] {
		return ErrPacketOrigin
	}
	key := v.TrustedKeys[s.ProducerKeyID]
	message, err := signedStatementMessage(packetOriginDomain, s)
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, message, attestation.Signature) {
		return ErrPacketOrigin
	}
	return nil
}

func (v PacketOriginVerifier) independentOf(reviewers map[string]ed25519.PublicKey) bool {
	for id, key := range v.TrustedKeys {
		_, overlap := reviewers[id]
		if overlap || len(key) != ed25519.PublicKeySize || artifact.DigestBytes(key) != id {
			return false
		}
	}
	// Also reject reused key material even if it is mislabelled in reviewer trust.
	for _, key := range reviewers {
		if _, overlap := v.TrustedKeys[artifact.DigestBytes(key)]; overlap {
			return false
		}
	}
	return true
}
