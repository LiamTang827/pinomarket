package protocol

import "regexp"

// Listing fixes one simulated YES offer for the lifetime of a network.
type Listing struct {
	ID         string
	PriceCents int64
}

var listingSlug = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func (l Listing) Valid() bool {
	return len(l.ID) <= 48 && listingSlug.MatchString(l.ID) && l.PriceCents >= 1 && l.PriceCents <= 99
}

func DefaultListing() Listing {
	return Listing{ID: "yes-1", PriceCents: 60}
}

type Result struct {
	Order  string `json:"order"`
	Status string `json:"status"`
	Filled int64  `json:"filled"`
	Cost   int64  `json:"cost_cents"`
}
type Market struct {
	Cash      map[string]int64 `json:"cash_cents"`
	Shares    map[string]int64 `json:"yes_shares"`
	Inventory int64            `json:"locked_seller_inventory"`
	Closed    bool             `json:"listing_cancelled"`
	processed map[string]bool
}

func NewMarket() *Market {
	return &Market{Cash: map[string]int64{"alice": 1000, "bob": 1000, "carol": 1000, "seller": 0}, Shares: map[string]int64{"alice": 0, "bob": 0, "carol": 0, "seller": 0}, Inventory: 10, processed: map[string]bool{}}
}

// Execute retains the original fixed offer for research scenarios.
func (m *Market) Execute(o Order) Result {
	return m.ExecuteListing(o, DefaultListing())
}

// ExecuteListing uses the offer from the trusted manifest, never the buyer's own quote.
func (m *Market) ExecuteListing(o Order, offer Listing) Result {
	if m.processed == nil {
		m.processed = map[string]bool{}
	}
	r := Result{Order: o.Ref(), Status: "invalid"}
	if m.processed[o.Ref()] {
		r.Status = "duplicate"
		return r
	}
	m.processed[o.Ref()] = true
	if !offer.Valid() || o.Listing != offer.ID {
		return r
	}
	if o.Kind == "cancel" {
		if o.Owner != "seller" {
			r.Status = "unauthorized"
			return r
		}
		if m.Closed {
			r.Status = "already_cancelled"
			return r
		}
		m.Shares["seller"] += m.Inventory
		m.Inventory = 0
		m.Closed = true
		r.Status = "cancelled"
		return r
	}
	if o.Kind != "buy" || o.Quantity <= 0 || o.Quantity > 1000000 || o.Limit < 0 || o.Owner == "seller" {
		return r
	}
	if _, ok := m.Cash[o.Owner]; !ok {
		r.Status = "unknown_account"
		return r
	}
	if m.Closed || m.Inventory == 0 {
		r.Status = "no_inventory"
		return r
	}
	if o.Limit < offer.PriceCents {
		r.Status = "limit_not_met"
		return r
	}
	fill := min(o.Quantity, m.Inventory)
	// All-or-fail funds check for the fill available at execution; no pre-reservation.
	if m.Cash[o.Owner] < fill*offer.PriceCents {
		r.Status = "insufficient_funds"
		return r
	}
	m.Cash[o.Owner] -= fill * offer.PriceCents
	m.Cash["seller"] += fill * offer.PriceCents
	m.Shares[o.Owner] += fill
	m.Inventory -= fill
	r.Status = "filled"
	if fill < o.Quantity {
		r.Status = "partially_filled"
	}
	r.Filled = fill
	r.Cost = fill * offer.PriceCents
	return r
}
