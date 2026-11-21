package decisionmemory

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Siddhant-K-code/distill/internal/artifact"
)

const (
	packetLimit = 512 << 10
	intentLimit = 128 << 10
)

var ErrEvidence = errors.New("synthetic evidence reference rejected")

type EvidenceTarget struct {
	Repo string `json:"repo"`
	PR   uint64 `json:"pr"`
	Task string `json:"task"`
	Base string `json:"base"`
	Head string `json:"head"`
}

// EvidenceFixture is an independent admission for a scope, packet digest and
// locator. The openers must return fresh local streams for pre-admitted files;
// they never receive a path from the packet.
type EvidenceFixture struct {
	Scope      Scope
	Target     EvidenceTarget
	OpenPacket func() (io.ReadCloser, error)
	OpenIntent func() (io.ReadCloser, error)
}

func (f EvidenceFixture) verify(scope Scope, approval ApprovalBinding, verifyOrigin func(string, EvidenceTarget) error, allowed func() bool) error {
	ref := approval.Packet
	sourceID, pointer, located := strings.Cut(ref.SourceLocator, "#")
	if f.Scope != scope || f.OpenPacket == nil || f.OpenIntent == nil || !f.Target.valid() ||
		approval.ChangeRevision != "synthetic-"+f.Target.Head || !artifact.ValidDigest(ref.SHA256) ||
		!located || !sourceIDPattern.MatchString(sourceID) || !intentPointer.MatchString(pointer) {
		return evidenceError("fixture admission or locator")
	}
	if err := verifyOrigin(ref.SHA256, f.Target); err != nil {
		return err
	}
	if !allowed() {
		return ErrDenied
	}
	raw, err := readEvidence(f.OpenPacket, packetLimit)
	if err != nil || artifact.DigestBytes(raw) != ref.SHA256 {
		return evidenceError("packet bytes or digest")
	}
	packet, err := evidenceObject(raw)
	if err != nil || packet["schema"] != "review-evidence-packet/v0" || packet["integrity"] != "VALID" ||
		!f.Target.matches(packet["target"]) {
		return evidenceError("packet schema, integrity, or target")
	}
	sources, _ := packet["sources"].([]any)
	if len(sources) == 0 || len(sources) > 64 {
		return evidenceError("source table size")
	}
	digests := make(map[string]string, len(sources))
	for _, item := range sources {
		row := object(item)
		id, _ := row["id"].(string)
		digest, _ := row["sha256"].(string)
		if !sourceIDPattern.MatchString(id) || digests[id] != "" || !artifact.ValidDigest(digest) ||
			row["admission"] != "SYNTHETIC" || row["version"] != json.Number("0") ||
			row["retained_path"] != "sources/"+id+".txt" {
			return evidenceError("source table entry")
		}
		digests[id] = digest
		if id == sourceID && row["type"] != "intent" {
			return evidenceError("locator is not an intent source")
		}
	}
	if digests[sourceID] == "" {
		return evidenceError("locator source is missing")
	}

	// Admit only the producer's intent summary or a canonical criterion index.
	// Scope the check to the one referenced row, not the rest of the schema.
	row := object(packet["intent"])
	var index int
	if token, criterion := strings.CutPrefix(pointer, "/criteria/"); criterion {
		index, err = strconv.Atoi(token)
		criteria, _ := packet["criteria"].([]any)
		if err != nil || index >= len(criteria) {
			return evidenceError("packet criterion index")
		}
		row = object(criteria[index])
	}
	locator := object(row["source"])
	if len(locator) != 2 || locator["source_id"] != sourceID || locator["pointer"] != pointer {
		return evidenceError("packet locator")
	}

	if !allowed() {
		return ErrDenied
	}
	raw, err = readEvidence(f.OpenIntent, intentLimit)
	if err != nil || artifact.DigestBytes(raw) != digests[sourceID] {
		return evidenceError("retained source bytes or digest")
	}
	intent, err := evidenceObject(raw)
	if err != nil || intent["schema"] != "review-evidence-intent/v0" || !f.Target.matches(intent["target"]) {
		return evidenceError("retained intent schema or target")
	}
	if pointer == "/summary" {
		if !sameText(intent["summary"], row["summary"]) {
			return evidenceError("retained summary pointer")
		}
	} else {
		criteria, _ := intent["criteria"].([]any)
		if index >= len(criteria) {
			return evidenceError("retained criterion index")
		}
		criterion := object(criteria[index])
		if !sameText(criterion["id"], row["id"]) || !sameText(criterion["text"], row["text"]) {
			return evidenceError("retained criterion pointer")
		}
	}
	return nil
}

var (
	sourceIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	intentPointer   = regexp.MustCompile(`^/(summary|criteria/(0|[1-9][0-9]{0,8}))$`)
	gitObjectID     = regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`)
)

func (t EvidenceTarget) valid() bool {
	owner, repo, ok := strings.Cut(t.Repo, "/")
	return ok && sourceIDPattern.MatchString(owner) && sourceIDPattern.MatchString(repo) &&
		t.PR > 0 && sourceIDPattern.MatchString(t.Task) && gitObjectID.MatchString(t.Base) &&
		gitObjectID.MatchString(t.Head) && len(t.Base) == len(t.Head) && t.Base != t.Head
}

func (t EvidenceTarget) matches(v any) bool {
	fields := object(v)
	return len(fields) == 5 && fields["repo"] == t.Repo && fields["pr"] == json.Number(strconv.FormatUint(t.PR, 10)) &&
		fields["task"] == t.Task && fields["base"] == t.Base && fields["head"] == t.Head
}

func sameText(v, expected any) bool {
	text, ok := v.(string)
	return ok && validText(text) && text == expected
}

func evidenceError(check string) error { return fmt.Errorf("%w: %s", ErrEvidence, check) }

func readEvidence(open func() (io.ReadCloser, error), limit int64) ([]byte, error) {
	r, err := open()
	if err != nil || r == nil {
		return nil, ErrEvidence
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(data)) > limit || !utf8.Valid(data) {
		return nil, ErrEvidence
	}
	return data, nil
}

func object(v any) map[string]any {
	obj, _ := v.(map[string]any)
	return obj
}

func evidenceObject(data []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := evidenceValue(decoder, 0)
	if err != nil || object(value) == nil {
		return nil, ErrEvidence
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, ErrEvidence
	}
	return object(value), nil
}

// Reject duplicate keys without assuming the producer's JSON serialization
// matches Distill's. Keep number tokens exact and bound parser recursion.
func evidenceValue(decoder *json.Decoder, depth int) (any, error) {
	if depth > 32 {
		return nil, ErrEvidence
	}
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		obj := map[string]any{}
		for decoder.More() {
			keyToken, err := decoder.Token()
			key, ok := keyToken.(string)
			if err != nil || !ok {
				return nil, ErrEvidence
			}
			if _, exists := obj[key]; exists {
				return nil, ErrEvidence
			}
			value, err := evidenceValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			obj[key] = value
		}
		if end, err := decoder.Token(); err != nil || end != json.Delim('}') {
			return nil, ErrEvidence
		}
		return obj, nil
	case json.Delim('['):
		var list []any
		for decoder.More() {
			value, err := evidenceValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		if end, err := decoder.Token(); err != nil || end != json.Delim(']') {
			return nil, ErrEvidence
		}
		return list, nil
	case json.Delim('}'), json.Delim(']'):
		return nil, ErrEvidence
	default:
		return token, nil
	}
}
