package market

import (
	"testing"
)

func TestNewMarketplace(t *testing.T) {
	m := NewMarketplace()
	if m == nil {
		t.Fatal("expected non-nil")
	}
}

func TestCreateListing(t *testing.T) {
	m := NewMarketplace()
	l := &Listing{ID: "listing-1", ProviderID: "p1"}
	m.CreateListing(l)
}

func TestPlaceBid(t *testing.T) {
	m := NewMarketplace()
	m.PlaceBid(&Bid{})
}
