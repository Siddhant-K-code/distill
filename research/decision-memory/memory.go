// Package decisionmemory is an offline, synthetic-only decision memory prototype.
package decisionmemory

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Siddhant-K-code/distill/internal/artifact"
)

type Scope struct {
	Repository string `json:"repository"`
	Decision   string `json:"decision"`
}

// SyntheticPacketRef identifies exact synthetic packet bytes and an admitted locator.
type SyntheticPacketRef struct {
	SHA256        string `json:"sha256"`
	SourceLocator string `json:"source_locator"`
}

type Record struct {
	ID               string             `json:"id"`
	Statement        string             `json:"statement"`
	Rationale        string             `json:"rationale"`
	Scope            Scope              `json:"scope"`
	Owner            string             `json:"owner"`
	SyntheticPacket  SyntheticPacketRef `json:"synthetic_packet"`
	ChangeRevision   string             `json:"change_revision"`
	EffectiveVersion uint64             `json:"effective_version"`
	Supersedes       []string           `json:"supersedes"`
	ApprovalRef      string             `json:"approval_ref"`
}

type Action string

const (
	BuildContext  Action = "build-context"
	ExportContext Action = "export-context"
)

var (
	ErrDenied        = errors.New("decision context permission denied")
	ErrCatalog       = errors.New("synthetic decision catalog unavailable")
	ErrInvalidRecord = errors.New("invalid record or supersession graph")
	ErrUnapproved    = errors.New("missing or invalid decision approval")
	ErrConflict      = errors.New("unresolved active decision conflict")
	ErrNoDecision    = errors.New("no decision effective at the requested version")
)

type Prototype struct {
	CurrentPermission func(principal string, resource Scope, action Action) (bool, error)
	LoadRecords       func(resource Scope) ([]Record, error)
	Approvals         ApprovalVerifier
	PacketOrigins     PacketOriginVerifier
	EvidenceFixtures  map[SyntheticPacketRef]EvidenceFixture
}

// Deliver builds a fresh snapshot for a trusted sink. Build sinks are internal;
// releasing bytes externally requires the export action.
func (p Prototype) Deliver(principal string, resource Scope, version uint64, action Action, sink func([]byte) error) error {
	if !validScope(resource) || !slug.MatchString(principal) || version == 0 || sink == nil ||
		(action != BuildContext && action != ExportContext) {
		return ErrDenied
	}
	allowed := func() bool {
		return p.permitted(principal, resource, BuildContext) &&
			(action == BuildContext || p.permitted(principal, resource, ExportContext))
	}
	if !allowed() {
		return ErrDenied
	}
	selected, err := p.selectContext(resource, version)
	// A revocation during catalog selection must not reach the evidence loader.
	if !allowed() {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	fixture := p.EvidenceFixtures[selected.approval.Packet]
	verifyOrigin := func(digest string, target EvidenceTarget) error {
		return p.PacketOrigins.verify(digest, target, p.Approvals.TrustedKeys)
	}
	err = fixture.verify(resource, selected.approval, verifyOrigin, allowed)
	if !allowed() {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	return sink(selected.data)
}

func (p Prototype) permitted(principal string, resource Scope, action Action) bool {
	if p.CurrentPermission == nil {
		return false
	}
	allow, err := p.CurrentPermission(principal, resource, action)
	return err == nil && allow
}

type selection struct {
	data     []byte
	approval ApprovalBinding
}

func (p Prototype) selectContext(resource Scope, version uint64) (selection, error) {
	if p.LoadRecords == nil {
		return selection{}, ErrCatalog
	}
	records, err := p.LoadRecords(resource)
	if err != nil {
		return selection{}, ErrCatalog
	}

	versions := make(map[string]uint64, len(records))
	for _, r := range records {
		if !validRecord(r, resource) || versions[r.ID] != 0 {
			return selection{}, ErrInvalidRecord
		}
		versions[r.ID] = r.EffectiveVersion
	}

	superseded := make(map[string]bool)
	for _, r := range records {
		seen := make(map[string]bool, len(r.Supersedes))
		for _, id := range r.Supersedes {
			// Strictly descending versions rule out cycles, including self-links.
			if v := versions[id]; v == 0 || v >= r.EffectiveVersion || seen[id] {
				return selection{}, ErrInvalidRecord
			}
			seen[id] = true
			if r.EffectiveVersion <= version {
				superseded[id] = true
			}
		}
	}

	var selected selection
	active := 0
	for _, r := range records {
		data, err := artifact.CanonicalJSON(r)
		if err != nil {
			return selection{}, ErrInvalidRecord
		}
		approved, err := p.Approvals.verify(r.ApprovalRef, resource, approvalBinding(r, data))
		if err != nil {
			return selection{}, ErrUnapproved
		}
		if r.EffectiveVersion <= version && !superseded[r.ID] {
			selected = selection{data: data, approval: approved}
			active++
		}
	}
	switch active {
	case 0:
		return selection{}, ErrNoDecision
	case 1:
		return selected, nil
	default:
		return selection{}, ErrConflict
	}
}

func approvalBinding(r Record, canonical []byte) ApprovalBinding {
	return ApprovalBinding{
		RecordSHA256:   artifact.DigestBytes(append([]byte("decision-memory/demo-record/v1\n"), canonical...)),
		Packet:         r.SyntheticPacket,
		ChangeRevision: r.ChangeRevision,
	}
}

var slug = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func validScope(s Scope) bool {
	return strings.HasPrefix(s.Repository, "synthetic-") && slug.MatchString(s.Repository) && slug.MatchString(s.Decision)
}

func validRecord(r Record, resource Scope) bool {
	return r.Scope == resource && slug.MatchString(r.ID) &&
		validText(r.Statement) && validText(r.Rationale) && slug.MatchString(r.Owner) &&
		artifact.ValidDigest(r.SyntheticPacket.SHA256) && validText(r.SyntheticPacket.SourceLocator) &&
		strings.HasPrefix(r.ChangeRevision, "synthetic-") && slug.MatchString(r.ChangeRevision) &&
		r.EffectiveVersion > 0 && r.Supersedes != nil && slug.MatchString(r.ApprovalRef)
}

func validText(s string) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) != "" && !strings.ContainsRune(s, '\x00')
}
