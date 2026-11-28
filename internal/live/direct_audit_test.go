package live

import "testing"

func TestDirectAuditRejectsUncertifiedState(t *testing.T) {
	f, _ := directFixture(t)
	s := NewState(f.manifest)
	if err := AuditState(f.manifest, s); err != nil {
		t.Fatalf("empty direct state: %v", err)
	}
	t.Run("nonce without certificate", func(t *testing.T) {
		modified := s.Clone()
		modified.Used["alice:1"] = "unregistered"
		if err := AuditState(f.manifest, modified); err == nil {
			t.Fatal("accepted an uncertified nonce reservation")
		}
	})
	t.Run("lock without registration", func(t *testing.T) {
		modified := s.Clone()
		modified.Active = &Lock{Number: 1, Height: 1, Items: []string{"unregistered"}}
		if err := AuditState(f.manifest, modified); err == nil {
			t.Fatal("accepted a lock with no matching admission evidence")
		}
	})
}

func TestDirectAuditBindsActiveLockAndCertificates(t *testing.T) {
	f, keys := directFixture(t)
	s := f.mustApply(t, NewState(f.manifest), 0, "open", nil, 1)
	certs := []DirectCertificate{
		directTestCertificate(t, f, keys, 0, 100),
		directTestCertificate(t, f, keys, 1, 200),
	}
	s = f.mustApply(t, s, 0, "direct_lock", DirectCandidate{Round: 1, Number: 1, Items: certs}, 2)
	if err := AuditState(f.manifest, s); err != nil {
		t.Fatalf("valid active lock: %v", err)
	}
	cases := []struct {
		name   string
		tamper func(*State)
	}{
		{"different lock membership", func(s *State) { s.Active.Items[0], s.Active.Items[1] = s.Active.Items[1], s.Active.Items[0] }},
		{"altered certificate", func(s *State) { s.Registrations[0].DirectCertificates[0].Promises[0].Signature[0] ^= 1 }},
		{"wrong nonce binding", func(s *State) { s.Used[certs[0].Packet.Ref()] = certs[1].Packet.ID() }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			modified := s.Clone()
			tc.tamper(modified)
			if err := AuditState(f.manifest, modified); err == nil {
				t.Fatal("accepted tampered direct state")
			}
		})
	}
}
