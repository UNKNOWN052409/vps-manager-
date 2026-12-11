// Package market implements the Execution Marketplace — the runtime dynamically
// acquires or releases external compute based on predicted needs.
//
// The marketplace connects compute buyers (workloads that need resources) with
// compute sellers (providers with spare capacity). Pricing is dynamic based
// on supply/demand.
//
// Market concepts:
//   - Listing: an offer to sell compute (node, price, specs, availability)
//   - Bid: a request to buy compute (workload, max price, required specs)
//   - Deal: a matched listing + bid
//   - Spot pricing: pricing based on current supply/demand
//   - Reserve pricing: fixed-price guaranteed capacity
package market

import (
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// ── Listing ──

// ListingState describes a compute listing's lifecycle.
type ListingState string

const (
	ListingActive    ListingState = "active"
	ListingDeal      ListingState = "dealt"
	ListingExpired   ListingState = "expired"
	ListingWithdrawn ListingState = "withdrawn"
)

// Listing is an offer to sell compute capacity.
type Listing struct {
	ID         string            `json:"id"`
	ProviderID string            `json:"provider_id"`
	NodeID     string            `json:"node_id"`
	CPUCores   int               `json:"cpu_cores"`
	RAMMB      int               `json:"ram_mb"`
	DiskMB     int               `json:"disk_mb"`
	PriceHour  float64           `json:"price_hour"` // $ per hour
	State      ListingState      `json:"state"`
	Available  bool              `json:"available"`
	CreatedAt  time.Time         `json:"created_at"`
	ExpiresAt  time.Time         `json:"expires_at"`
	Tags       map[string]string `json:"tags,omitempty"`
}

// ── Bid ──

// Bid is a request to buy compute capacity.
type Bid struct {
	ID         string    `json:"id"`
	WorkloadID string    `json:"workload_id"`
	MaxPrice   float64   `json:"max_price"` // max $ per hour
	CPUCores   int       `json:"cpu_cores"`
	RAMMB      int       `json:"ram_mb"`
	DiskMB     int       `json:"disk_mb"`
	Duration   string    `json:"duration"` // expected usage duration
	CreatedAt  time.Time `json:"created_at"`
}

// ── Deal ──

// Deal is a matched listing + bid.
type Deal struct {
	ID        string    `json:"id"`
	ListingID string    `json:"listing_id"`
	BidID     string    `json:"bid_id"`
	NodeID    string    `json:"node_id"`
	Price     float64   `json:"price"` // agreed price
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Status    string    `json:"status"` // "active", "completed", "terminated"
}

// ── Marketplace ──

// Marketplace matches compute buyers with sellers.
type Marketplace struct {
	mu        sync.RWMutex
	listings  map[string]*Listing
	bids      map[string]*Bid
	deals     map[string]*Deal
	history   []Deal
	spotPrice float64 // current average spot price
}

// NewMarketplace creates the execution marketplace.
func NewMarketplace() *Marketplace {
	return &Marketplace{
		listings:  make(map[string]*Listing),
		bids:      make(map[string]*Bid),
		deals:     make(map[string]*Deal),
		spotPrice: 0.10, // default $0.10/hour
	}
}

// CreateListing posts compute capacity for sale.
func (m *Marketplace) CreateListing(l *Listing) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l.State = ListingActive
	l.CreatedAt = time.Now()
	if l.ExpiresAt.IsZero() {
		l.ExpiresAt = time.Now().Add(24 * time.Hour)
	}
	m.listings[l.ID] = l
	slog.Info("New market listing", "id", l.ID, "cores", l.CPUCores, "price_hour", l.PriceHour)

	// Update spot price (running average)
	m.spotPrice = m.spotPrice*0.9 + l.PriceHour*0.1
}

// PlaceBid submits a request to buy compute.
func (m *Marketplace) PlaceBid(b *Bid) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b.CreatedAt = time.Now()
	m.bids[b.ID] = b

	// Try to match immediately
	if deal := m.matchBid(b); deal != nil {
		m.deals[deal.ID] = deal
		m.history = append(m.history, *deal)
		if len(m.history) > 1000 {
			m.history = m.history[1:]
		}

		// Mark listing as dealt
		if listing, ok := m.listings[deal.ListingID]; ok {
			listing.State = ListingDeal
			listing.Available = false
		}

		slog.Info("Market deal made", "buyer", b.ID, "listing", deal.ListingID, "price", deal.Price)
	}
}

// matchBid tries to find a suitable listing for a bid.
func (m *Marketplace) matchBid(b *Bid) *Deal {
	var bestListing *Listing
	bestScore := -1.0

	for _, l := range m.listings {
		if l.State != ListingActive || !l.Available {
			continue
		}
		if l.ExpiresAt.Before(time.Now()) {
			l.State = ListingExpired
			continue
		}

		// Check specs
		if l.CPUCores < b.CPUCores || l.RAMMB < b.RAMMB || l.DiskMB < b.DiskMB {
			continue
		}

		// Check price
		if l.PriceHour > b.MaxPrice {
			continue
		}

		// Score: price proximity + spec fit
		priceScore := 1.0 - (l.PriceHour / b.MaxPrice)
		specScore := float64(l.CPUCores-b.CPUCores+l.RAMMB-b.RAMMB) / float64(l.CPUCores+l.RAMMB)
		totalScore := priceScore*0.6 + specScore*0.4

		if totalScore > bestScore {
			bestScore = totalScore
			bestListing = l
		}
	}

	if bestListing == nil {
		return nil
	}

	return &Deal{
		ID:        fmt.Sprintf("deal-%x", time.Now().UnixNano()),
		ListingID: bestListing.ID,
		BidID:     b.ID,
		NodeID:    bestListing.NodeID,
		Price:     bestListing.PriceHour,
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(1 * time.Hour), // default 1-hour deal
		Status:    "active",
	}
}

// GetDeal returns a deal by ID.
func (m *Marketplace) GetDeal(id string) *Deal {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.deals[id]
}

// ActiveListings returns all active (unsold) listings.
func (m *Marketplace) ActiveListings() []*Listing {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []*Listing
	for _, l := range m.listings {
		if l.State == ListingActive && l.Available {
			out = append(out, l)
		}
	}
	return out
}

// RecentDeals returns the last N deals.
func (m *Marketplace) RecentDeals(n int) []Deal {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if n > len(m.history) {
		n = len(m.history)
	}
	return m.history[len(m.history)-n:]
}

// SpotPrice returns the current average spot price.
func (m *Marketplace) SpotPrice() float64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.spotPrice
}

// Stats returns marketplace statistics.
func (m *Marketplace) Stats() map[string]interface{} {
	m.mu.RLock()
	defer m.mu.RUnlock()

	activeListings := 0
	for _, l := range m.listings {
		if l.State == ListingActive {
			activeListings++
		}
	}

	return map[string]interface{}{
		"active_listings": activeListings,
		"pending_bids":    len(m.bids),
		"active_deals":    len(m.deals),
		"total_deals":     len(m.history),
		"spot_price":      m.spotPrice,
	}
}
