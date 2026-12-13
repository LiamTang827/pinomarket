package live

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LiamTang827/pinomarket/protocol"
)

func TestPilotListingTerms(t *testing.T) {
	init := func(args ...string) (string, error) {
		dir := filepath.Join(t.TempDir(), "pilot")
		return dir, RunPilotInitCLI(append([]string{"-dir", dir, "-validators", pilotTestHosts}, args...))
	}
	for _, args := range [][]string{
		{"-listing", "brazil"}, {"-price", "24"}, {"-price", "0"},
		{"-listing", "", "-price", "0"}, {"-listing", "brazil", "-price", "0"},
		{"-listing", "brazil", "-price", "100"}, {"-listing", "brazil", "-price", "-1"},
		{"-listing", "BR", "-price", "24"}, {"-listing", "../brazil", "-price", "24"},
		{"-listing", strings.Repeat("a", 49), "-price", "24"},
	} {
		if _, err := init(args...); err == nil {
			t.Fatalf("accepted bad listing flags %v", args)
		}
	}
	if err := (Policy{Listing: "br", PriceCents: 24, EVM: true}).validateOffer(); err == nil {
		t.Fatal("combined an EVM network with a local listing")
	}
	dir, err := init("-listing", "brazil-2030", "-price", "24")
	if err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest(filepath.Join(dir, "public"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Policy.Listing != "brazil-2030" || m.Policy.PriceCents != 24 {
		t.Fatalf("wrong genesis terms: %+v", m.Policy)
	}
	for _, mutate := range []func(*Policy){
		func(p *Policy) { p.Listing = "different" },
		func(p *Policy) { p.PriceCents++ },
	} {
		changed := m
		mutate(&changed.Policy)
		if changed.ContextID() == m.Context || changed.Validate() == nil {
			t.Fatal("changed listing terms under an existing network context")
		}
	}
}

func TestPilotExecutesAndAuditsGenesisListing(t *testing.T) {
	f := newLiveTestFixture(t)
	p := &f.manifest.Policy
	if raw := JSON(p); bytes.Contains(raw, []byte("listing")) || bytes.Contains(raw, []byte("price_cents")) {
		t.Fatal("default terms changed legacy context serialization")
	}
	p.Listing, p.PriceCents = "brazil", 24
	f.manifest.Context = f.manifest.ContextID()
	s := f.mustApply(t, NewState(f.manifest), 0, "open", nil, 1)
	alice, err := NewPacket(f.manifest, 1, protocol.Order{
		Owner: "alice", Kind: "buy", Listing: "brazil", Quantity: 7, Limit: 26,
	}, f.users["alice"])
	if err != nil {
		t.Fatal(err)
	}
	bob := f.packet(t, 1, "bob", 0) // Still targets the old yes-1 listing.
	var lists []FinalList
	for i := 0; i < p.Quorum; i++ {
		lists = append(lists, f.list(i, 1, alice, bob))
	}
	s = f.serve(t, f.register(t, s, 1, 5, lists...), 7)
	if len(s.Results) != 2 || s.Results[0] != (protocol.Result{Order: "alice:0", Status: "filled", Filled: 7, Cost: 168}) ||
		s.Results[1] != (protocol.Result{Order: "bob:0", Status: "invalid"}) || s.Market.Inventory != 3 {
		t.Fatalf("wrong per-listing execution: %+v", s.Results)
	}
	if err := AuditState(f.manifest, s); err != nil {
		t.Fatal(err)
	}
	// Even a balanced ledger must not substitute the buyer's limit for the fixed price.
	s.Results[0].Cost += 14
	s.Market.Cash["alice"] -= 14
	s.Market.Cash["seller"] += 14
	if err := AuditState(f.manifest, s); err == nil {
		t.Fatal("auditor accepted altered execution price")
	}
}
