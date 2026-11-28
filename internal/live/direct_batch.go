package live

import (
	"errors"
	"sort"
)

// DirectCertificate is the order and the signed evidence available to any
// validator. Nothing in a validator's local inbox contributes to its score.
type DirectCertificate struct {
	Packet   Packet    `json:"packet"`
	Promises []Promise `json:"promises"`
}

type DirectCandidate struct {
	Round  int                 `json:"round"`
	Number int                 `json:"number"`
	Items  []DirectCertificate `json:"items"`
}

func directCertificateScore(m Manifest, cert DirectCertificate) (int64, error) {
	if err := cert.Packet.ValidateAdmission(m); err != nil {
		return 0, err
	}
	if len(cert.Promises) < m.Policy.Quorum || len(cert.Promises) > m.Policy.Nodes {
		return 0, errors.New("invalid number of direct admission promises")
	}
	seen := make(map[string]bool, len(cert.Promises))
	times := make(map[string]int64, m.Policy.Nodes)
	for _, promise := range cert.Promises {
		if !promise.matches(cert.Packet) || seen[promise.Node] {
			return 0, errors.New("duplicate or mismatched direct admission promise")
		}
		if err := promise.Validate(m); err != nil {
			return 0, err
		}
		seen[promise.Node] = true
		for _, obs := range promise.DirectObservations {
			// An equivocating observer still gets only one timestamp. Using
			// its earliest signed time is deterministic across all replicas.
			if old, ok := times[obs.Node]; !ok || obs.ReceivedUnixNano < old {
				times[obs.Node] = obs.ReceivedUnixNano
			}
		}
	}
	if len(times) < m.Policy.Quorum || len(times) <= m.Policy.Faults {
		return 0, errors.New("insufficient direct timing evidence")
	}
	sorted := make([]int64, 0, len(times))
	for _, stamp := range times {
		sorted = append(sorted, stamp)
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return sorted[m.Policy.Faults], nil
}

// directCandidateIDs authenticates every order and verifies the proposed order
// before it can be used for locking or public auditing.
func directCandidateIDs(m Manifest, c DirectCandidate) ([]string, error) {
	if !m.Policy.DirectBatch || c.Round < 1 || c.Number < 1 || len(c.Items) == 0 || len(c.Items) > m.Policy.ServiceCapacity {
		return nil, errors.New("invalid direct batch size or context")
	}
	ids := make([]string, 0, len(c.Items))
	refs := make(map[string]bool, len(c.Items))
	var lastScore int64
	for _, cert := range c.Items {
		ref := cert.Packet.Ref()
		if cert.Packet.Header.Round != c.Round || refs[ref] {
			return nil, errors.New("conflicting command or admission epoch in direct batch")
		}
		score, err := directCertificateScore(m, cert)
		if err != nil {
			return nil, err
		}
		id := cert.Packet.ID()
		if len(ids) > 0 && (score < lastScore || (score == lastScore && id <= ids[len(ids)-1])) {
			return nil, errors.New("invalid direct batch order")
		}
		refs[ref] = true
		ids = append(ids, id)
		lastScore = score
	}
	return ids, nil
}

func (s *State) applyDirectLock(m Manifest, candidate DirectCandidate, height int64) error {
	r := s.Round
	if r == nil || candidate.Round != r.Number || candidate.Number != len(s.Services)+1 || s.Active != nil || len(s.Queue) != 0 {
		return errors.New("invalid direct batch epoch, service number, or active lock")
	}
	if height < r.CloseHeight && len(candidate.Items) != m.Policy.ServiceCapacity {
		return errors.New("short direct batch before public cutoff")
	}
	ids, err := directCandidateIDs(m, candidate)
	if err != nil {
		return err
	}
	for _, cert := range candidate.Items {
		if s.Used[cert.Packet.Ref()] != "" {
			return errors.New("direct batch reuses a locked command")
		}
	}
	for i, cert := range candidate.Items {
		s.Orders[ids[i]] = cert.Packet
		s.Used[cert.Packet.Ref()] = ids[i]
	}
	s.Queue = append(s.Queue, ids...)
	s.Registrations = append(s.Registrations, Registration{Round: r.Number, Height: height, Items: ids, DirectCertificates: candidate.Items})
	s.Active = newServiceLock(m, candidate.Number, height, ids)
	return nil
}
