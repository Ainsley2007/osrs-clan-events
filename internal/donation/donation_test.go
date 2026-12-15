package donation

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
)

// memStore is an in-memory Store.
type memStore struct {
	donations []*database.Donation
	spending  []*database.DonationSpending
	err       error // returned by every method when set
}

func (m *memStore) SaveDonation(_ context.Context, d *database.Donation) error {
	if m.err != nil {
		return m.err
	}
	m.donations = append(m.donations, d)
	return nil
}

func (m *memStore) DonationsByGuild(_ context.Context, guildID string) ([]*database.Donation, error) {
	if m.err != nil {
		return nil, m.err
	}
	var out []*database.Donation
	for _, d := range m.donations {
		if d.GuildID == guildID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (m *memStore) SaveDonationSpending(_ context.Context, s *database.DonationSpending) error {
	if m.err != nil {
		return m.err
	}
	m.spending = append(m.spending, s)
	return nil
}

func (m *memStore) TotalSpent(_ context.Context, guildID string) (int64, error) {
	if m.err != nil {
		return 0, m.err
	}
	var total int64
	for _, s := range m.spending {
		if s.GuildID == guildID {
			total += s.Amount
		}
	}
	return total, nil
}

// names maps Discord IDs to names; unknown IDs fail to resolve.
type names map[string]string

func (n names) UserName(id string) (string, error) {
	if name, ok := n[id]; ok {
		return name, nil
	}
	return "", errors.New("unknown user")
}

func donated(guildID, userID string, amount int64) *database.Donation {
	return &database.Donation{GuildID: guildID, DiscordUserID: userID, Amount: amount}
}

func TestAddDonation(t *testing.T) {
	store := &memStore{}
	svc := NewService(store, names{}, nil)

	if err := svc.AddDonation(t.Context(), "g1", "u1", 5_000_000, "admin"); err != nil {
		t.Fatalf("AddDonation() error = %v", err)
	}
	if len(store.donations) != 1 {
		t.Fatalf("AddDonation() saved %d donations, want 1", len(store.donations))
	}
	got := store.donations[0]
	if got.GuildID != "g1" || got.DiscordUserID != "u1" || got.Amount != 5_000_000 || got.CreatedBy != "admin" || got.CreatedAt.IsZero() {
		t.Errorf("AddDonation() saved %+v, want g1/u1/5000000 by admin with a timestamp", got)
	}

	for _, amount := range []int64{0, -1} {
		if err := svc.AddDonation(t.Context(), "g1", "u1", amount, "admin"); err == nil {
			t.Errorf("AddDonation(amount %d) succeeded, want an error", amount)
		}
	}
	if len(store.donations) != 1 {
		t.Errorf("invalid AddDonation calls saved donations: %d stored, want 1", len(store.donations))
	}
}

func TestUseFunds(t *testing.T) {
	tests := []struct {
		name      string
		amount    int64
		wantErr   string // substring; "" means success
		wantSaved bool
	}{
		{"within_balance", 3_000_000, "", true},
		{"exact_balance", 4_000_000, "", true},
		{"over_balance", 4_000_001, "insufficient funds: available 4m", false},
		{"zero", 0, "must be positive", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 5m donated, 1m already spent: 4m available. Other guilds don't count.
			store := &memStore{
				donations: []*database.Donation{donated("g1", "u1", 5_000_000), donated("g2", "u2", 100_000_000)},
				spending:  []*database.DonationSpending{{GuildID: "g1", Amount: 1_000_000}},
			}
			svc := NewService(store, names{}, nil)

			err := svc.UseFunds(t.Context(), "g1", tt.amount, "event prizes", "admin")

			if tt.wantErr == "" && err != nil {
				t.Fatalf("UseFunds(%d) error = %v, want nil", tt.amount, err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("UseFunds(%d) error = %v, want it to contain %q", tt.amount, err, tt.wantErr)
			}
			if saved := len(store.spending) == 2; saved != tt.wantSaved {
				t.Errorf("UseFunds(%d) saved spending = %v, want %v", tt.amount, saved, tt.wantSaved)
			}
		})
	}
}

func TestFundsSummary(t *testing.T) {
	store := &memStore{
		donations: []*database.Donation{donated("g1", "u1", 2_000_000), donated("g1", "u2", 3_000_000)},
		spending:  []*database.DonationSpending{{GuildID: "g1", Amount: 1_500_000}},
	}
	svc := NewService(store, names{}, nil)

	got, err := svc.FundsSummary(t.Context(), "g1")
	if err != nil {
		t.Fatalf("FundsSummary() error = %v", err)
	}
	want := &FundsSummary{TotalDonated: 5_000_000, TotalSpent: 1_500_000, Available: 3_500_000}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("FundsSummary() mismatch (-want +got):\n%s", diff)
	}
}

func TestDonationLeaderboard(t *testing.T) {
	store := &memStore{donations: []*database.Donation{
		donated("g1", "alice", 1_000_000),
		donated("g1", "alice", 2_000_000), // alice: 3m total
		donated("g1", "bob", 3_000_000),   // ties with alice
		donated("g1", "carol", 500_000),
		donated("g1", "gone", 700_000), // name can't be resolved
		donated("g1", "zero", 0),       // never shown
		donated("g2", "dave", 9_000_000),
	}}
	svc := NewService(store, names{"alice": "Alice", "bob": "Bob", "carol": "Carol"}, nil)

	got, err := svc.DonationLeaderboard(t.Context(), "g1")
	if err != nil {
		t.Fatalf("DonationLeaderboard() error = %v", err)
	}
	// Ties share a rank and are ordered by name; the next rank skips ahead.
	want := []LeaderboardEntry{
		{DiscordID: "alice", DiscordName: "Alice", TotalAmount: 3_000_000, CurrentRank: 1},
		{DiscordID: "bob", DiscordName: "Bob", TotalAmount: 3_000_000, CurrentRank: 1},
		{DiscordID: "gone", DiscordName: "Unknown User", TotalAmount: 700_000, CurrentRank: 3},
		{DiscordID: "carol", DiscordName: "Carol", TotalAmount: 500_000, CurrentRank: 4},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("DonationLeaderboard() mismatch (-want +got):\n%s", diff)
	}
}

func TestStoreErrors(t *testing.T) {
	storeErr := errors.New("database is locked")
	svc := NewService(&memStore{err: storeErr}, names{}, nil)
	ctx := t.Context()

	if _, err := svc.FundsSummary(ctx, "g1"); !errors.Is(err, storeErr) {
		t.Errorf("FundsSummary() error = %v, want %v", err, storeErr)
	}
	if _, err := svc.DonationLeaderboard(ctx, "g1"); !errors.Is(err, storeErr) {
		t.Errorf("DonationLeaderboard() error = %v, want %v", err, storeErr)
	}
	if err := svc.UseFunds(ctx, "g1", 1, "", "admin"); !errors.Is(err, storeErr) {
		t.Errorf("UseFunds() error = %v, want %v", err, storeErr)
	}
	if err := svc.AddDonation(ctx, "g1", "u1", 1, "admin"); !errors.Is(err, storeErr) {
		t.Errorf("AddDonation() error = %v, want %v", err, storeErr)
	}
}

func TestFormatAmountM(t *testing.T) {
	for _, tt := range []struct {
		gp   int64
		want string
	}{{1_500_000, "1.5m"}, {4_000_000, "4m"}, {250_000, "0.25m"}} {
		if got := formatAmountM(tt.gp); got != tt.want {
			t.Errorf("formatAmountM(%d) = %q, want %q", tt.gp, got, tt.want)
		}
	}
}
