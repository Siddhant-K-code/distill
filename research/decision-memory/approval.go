package decisionmemory

import (
	"crypto/ed25519"

	"github.com/Siddhant-K-code/distill/internal/artifact"
)

const approvalDomain = "decision-memory/demo-approval/v1\n"

type ApprovalBinding struct {
	RecordSHA256   string             `json:"record_sha256"`
	Packet         SyntheticPacketRef `json:"synthetic_packet"`
	ChangeRevision string             `json:"change_revision"`
}

type ApprovalStatement struct {
	ApprovalRef   string          `json:"approval_ref"`
	Scope         Scope           `json:"scope"`
	ReviewerKeyID string          `json:"reviewer_key_id"`
	Binding       ApprovalBinding `json:"binding"`
}

type SignedApproval struct {
	Statement ApprovalStatement
	Signature []byte
}

// ApprovalVerifier receives untrusted signatures separately from trusted key
// and scope configuration. Key IDs are SHA-256 digests of raw public keys.
type ApprovalVerifier struct {
	LoadApproval     func(ref string) (SignedApproval, error)
	TrustedKeys      map[string]ed25519.PublicKey
	AllowedReviewers map[Scope]map[string]bool
}

func (v ApprovalVerifier) verify(ref string, scope Scope, expected ApprovalBinding) (ApprovalBinding, error) {
	if v.LoadApproval == nil {
		return ApprovalBinding{}, ErrUnapproved
	}
	approval, err := v.LoadApproval(ref)
	s := approval.Statement
	if err != nil || s.ApprovalRef != ref || s.Scope != scope || s.Binding != expected ||
		!v.AllowedReviewers[scope][s.ReviewerKeyID] {
		return ApprovalBinding{}, ErrUnapproved
	}
	key := v.TrustedKeys[s.ReviewerKeyID]
	if len(key) != ed25519.PublicKeySize || artifact.DigestBytes(key) != s.ReviewerKeyID {
		return ApprovalBinding{}, ErrUnapproved
	}
	message, err := approvalMessage(s)
	if err != nil || !ed25519.Verify(key, message, approval.Signature) {
		return ApprovalBinding{}, ErrUnapproved
	}
	return s.Binding, nil
}

func approvalMessage(s ApprovalStatement) ([]byte, error) {
	return signedStatementMessage(approvalDomain, s)
}

func signedStatementMessage(domain string, statement any) ([]byte, error) {
	data, err := artifact.CanonicalJSON(statement)
	if err != nil {
		return nil, err
	}
	return append([]byte(domain), data...), nil
}
